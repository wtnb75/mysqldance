package dump

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
)

// TestD1WranglerRestore restores the --target d1 output into the local
// Cloudflare D1 of wrangler in Docker and compares every table and view with
// the sqlite3 restore of the same <db>.d1.sql. It runs in
// task test:integration:d1 (not in task test:integration): the node image,
// the wrangler package and the workerd version come from
// MYSQLDANCE_TEST_D1_NODE_IMAGE, MYSQLDANCE_TEST_D1_WRANGLER and
// MYSQLDANCE_TEST_D1_WORKERD, and without them the test is skipped.
//
// Besides the sample_main fixture it streams a row so large that its single
// INSERT statement is just under the 100,000-byte limit of D1, a table split
// over several INSERT statements, and a pair of tables with a foreign-key
// cycle loaded in table-name order.
func TestD1WranglerRestore(t *testing.T) {
	e := newEnv(t)
	nodeImage := os.Getenv("MYSQLDANCE_TEST_D1_NODE_IMAGE")
	wrangler := os.Getenv("MYSQLDANCE_TEST_D1_WRANGLER")
	workerd := os.Getenv("MYSQLDANCE_TEST_D1_WORKERD")
	if nodeImage == "" || wrangler == "" || workerd == "" {
		t.Skip("MYSQLDANCE_TEST_D1_NODE_IMAGE, MYSQLDANCE_TEST_D1_WRANGLER or MYSQLDANCE_TEST_D1_WORKERD is not set")
	}
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Fatalf("sqlite3 is needed to compare the D1 restore: %v", err)
	}
	docker := newD1Docker(t, nodeImage)
	wranglerExe := docker.installWrangler(t, wrangler, workerd)

	t.Run("sample_main", func(t *testing.T) {
		t.Cleanup(func() {
			if _, err := e.admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `sample_main`"); err != nil {
				t.Errorf("drop sample_main: %v", err)
			}
		})
		loadSampleMain(t, e)
		d1WranglerCheck(t, e, docker, wranglerExe, "sample_main")
	})

	t.Run("near limit, split INSERT and cycle", func(t *testing.T) {
		db := uniqueName(t)
		e.createDB(t, db)
		e.exec(t,
			"CREATE TABLE near_limit (id INT NOT NULL PRIMARY KEY, s LONGTEXT NOT NULL)",
			// 99,959 bytes of text make the one-row INSERT statement 99,999
			// bytes (32 bytes of head, 6 around the text and ";\n").
			"INSERT INTO near_limit VALUES (1, REPEAT('a', 99959))",
			"CREATE TABLE multi_insert (id INT NOT NULL PRIMARY KEY, s VARCHAR(1000) NOT NULL)",
			"INSERT INTO multi_insert WITH RECURSIVE seq AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM seq WHERE n < 300)"+
				" SELECT n, REPEAT(CHAR(97 + n % 26), 400) FROM seq",
			"CREATE TABLE cyc_a (id INT NOT NULL PRIMARY KEY, b_id INT NULL)",
			"CREATE TABLE cyc_b (id INT NOT NULL PRIMARY KEY, a_id INT NULL)",
			"INSERT INTO cyc_a (id, b_id) VALUES (1, NULL), (2, NULL)",
			"INSERT INTO cyc_b (id, a_id) VALUES (10, 1), (20, 2)",
			"UPDATE cyc_a SET b_id = 10 WHERE id = 1",
			"UPDATE cyc_a SET b_id = 20 WHERE id = 2",
			"ALTER TABLE cyc_a ADD CONSTRAINT cyc_a_b_fk FOREIGN KEY (b_id) REFERENCES cyc_b (id)",
			"ALTER TABLE cyc_b ADD CONSTRAINT cyc_b_a_fk FOREIGN KEY (a_id) REFERENCES cyc_a (id)",
		)
		text := d1WranglerCheck(t, e, docker, wranglerExe, db)
		// The fixture must really reach the cases the test is for: a statement
		// just under the D1 limit, two INSERT statements, and the cycle present
		// in the schema.
		const nearHead = "INSERT INTO `near_limit` VALUES\n"
		i := strings.Index(text, nearHead)
		if i < 0 {
			t.Fatalf("the output has no near_limit INSERT")
		}
		stmtLen := strings.Index(text[i:], ";\n") + 2
		if stmtLen < 99900 || stmtLen >= 100000 {
			t.Errorf("near_limit INSERT is %d bytes, want close to but under 100000", stmtLen)
		}
		if n := strings.Count(text, "INSERT INTO `multi_insert` VALUES\n"); n < 2 {
			t.Errorf("multi_insert has %d INSERT statements, want at least 2", n)
		}
		for _, want := range []string{
			"FOREIGN KEY (`b_id`) REFERENCES `cyc_b` (`id`)",
			"FOREIGN KEY (`a_id`) REFERENCES `cyc_a` (`id`)",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("the schema lacks %q", want)
			}
		}
	})
}

// loadSampleMain loads scripts/sample/10-sample_main.sql into the test server,
// the same way task sample:up does, and makes sample_main current on e.admin.
func loadSampleMain(t *testing.T, e *env) {
	t.Helper()
	path := filepath.Join("..", "..", "scripts", "sample", "10-sample_main.sql")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mc := e.mc.Clone()
	mc.DBName = ""
	mc.MultiStatements = true
	db, err := sql.Open("mysql", mc.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(context.Background(), string(text)); err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	if _, err := e.admin.ExecContext(context.Background(), "USE `sample_main`"); err != nil {
		t.Fatalf("use sample_main: %v", err)
	}
}

// d1WranglerCheck dumps db with --target d1, restores <db>.d1.sql into the
// local D1 and into SQLite with the sqlite3 command, compares every table and
// view, and returns the dumped file.
func d1WranglerCheck(t *testing.T, e *env, docker *d1Docker, wranglerExe, db string) string {
	t.Helper()
	dir := t.TempDir()
	e.dumpD1(t, dir, datafile.Options{}, db)
	files := readFiles(t, dir)
	name := naming.D1File(db)
	text, ok := files[name]
	if !ok || len(files) != 1 {
		t.Fatalf("d1 output = %v, want only %s", keys(files), name)
	}
	lite := restoreSQLiteCLI(t, dir)
	d1 := docker.restore(t, wranglerExe, db, filepath.Join(dir, name))
	compareAllSQLiteRows(t, db, lite, d1)
	return text
}

// d1Docker is one running Docker container of the pinned node image. The test
// gives files to it with docker cp and runs wrangler with docker exec, so no
// host directory is mounted into the container.
type d1Docker struct {
	id  string
	seq int
}

// newD1Docker starts a container of image and stops it at cleanup.
func newD1Docker(t *testing.T, image string) *d1Docker {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("docker is not available: %v", err)
	}
	// Output() keeps pull progress (stderr) out of the container id (stdout).
	var stderr bytes.Buffer
	cmd := exec.Command("docker", "run", "-d",
		"-e", "HOME=/tmp", "-e", "WRANGLER_SEND_METRICS=false",
		image, "sleep", "infinity")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("start %s: %v\n%s", image, err, stderr.String())
	}
	d := &d1Docker{id: strings.TrimSpace(string(out))}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", d.id).Run() })
	return d
}

// run runs one docker command in the container and returns what it printed.
func (d *d1Docker) run(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

// installWrangler installs wrangler with the workerd version pinned by workerd
// into the container with npm and returns the wrangler command path. wrangler
// 4.162.0 pins workerd 1.20261113.1, which fails in TCMalloc's MmapAligned on
// a host with a 39-bit virtual address space, so the test overrides it.
func (d *d1Docker) installWrangler(t *testing.T, wrangler, workerd string) string {
	t.Helper()
	name, version, ok := strings.Cut(wrangler, "@")
	if !ok || name == "" || version == "" {
		t.Fatalf("MYSQLDANCE_TEST_D1_WRANGLER = %q, want name@version", wrangler)
	}
	if workerd == "" {
		t.Fatal("MYSQLDANCE_TEST_D1_WORKERD is empty")
	}
	const dir = "/tool"
	if out, err := d.run("exec", d.id, "mkdir", "-p", dir); err != nil {
		t.Fatalf("mkdir %s: %v\n%s", dir, err, out)
	}
	pkg := struct {
		Name         string            `json:"name"`
		Private      bool              `json:"private"`
		Dependencies map[string]string `json:"dependencies"`
		Overrides    map[string]string `json:"overrides"`
	}{
		Name:         "mysqldance-test-d1",
		Private:      true,
		Dependencies: map[string]string{name: version},
		Overrides:    map[string]string{"workerd": workerd},
	}
	body, err := json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "package.json")
	if err := os.WriteFile(local, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := d.run("cp", local, d.id+":"+dir+"/package.json"); err != nil {
		t.Fatalf("copy package.json: %v\n%s", err, out)
	}
	out, err := d.run("exec", "-w", dir, d.id, "npm", "install", "--no-audit", "--no-fund", "--no-progress")
	if err != nil {
		t.Fatalf("npm install %s with workerd %s: %v\n%s", wrangler, workerd, err, out)
	}
	exe := dir + "/node_modules/.bin/wrangler"
	if out, err := d.run("exec", d.id, "test", "-x", exe); err != nil {
		t.Fatalf("wrangler not found at %s: %v\n%s", exe, err, out)
	}
	return exe
}

// d1WranglerConfig returns the wrangler.json for one local D1 database.
func d1WranglerConfig(db string) ([]byte, error) {
	type d1Database struct {
		Binding      string `json:"binding"`
		DatabaseName string `json:"database_name"`
		DatabaseID   string `json:"database_id"`
	}
	cfg := struct {
		Name              string       `json:"name"`
		CompatibilityDate string       `json:"compatibility_date"`
		D1Databases       []d1Database `json:"d1_databases"`
	}{
		Name:              "mysqldance-test",
		CompatibilityDate: "2024-01-01",
		D1Databases: []d1Database{{
			Binding:      "DB",
			DatabaseName: db,
			DatabaseID:   "00000000-0000-0000-0000-000000000000",
		}},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// restore streams sqlFile into one local D1 database through wrangler, copies
// the SQLite file wrangler kept under --persist-to back, and returns it open.
func (d *d1Docker) restore(t *testing.T, wranglerExe, db, sqlFile string) *sql.DB {
	t.Helper()
	d.seq++
	work := "/work/" + strconv.Itoa(d.seq)
	if out, err := d.run("exec", d.id, "mkdir", "-p", work); err != nil {
		t.Fatalf("mkdir %s: %v\n%s", work, err, out)
	}
	cfg, err := d1WranglerConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	cfgLocal := filepath.Join(t.TempDir(), "wrangler.json")
	if err := os.WriteFile(cfgLocal, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := d.run("cp", cfgLocal, d.id+":"+work+"/wrangler.json"); err != nil {
		t.Fatalf("copy wrangler.json: %v\n%s", err, out)
	}
	if out, err := d.run("cp", sqlFile, d.id+":"+work+"/"+filepath.Base(sqlFile)); err != nil {
		t.Fatalf("copy %s: %v\n%s", filepath.Base(sqlFile), err, out)
	}
	out, err := d.run("exec", "-w", work, "-e", "WRANGLER_SEND_METRICS=false", d.id,
		wranglerExe, "d1", "execute", "DB", "--local",
		"--config", work+"/wrangler.json", "--persist-to", work+"/state",
		"--file", work+"/"+filepath.Base(sqlFile))
	if err != nil {
		t.Fatalf("wrangler d1 execute %s: %v\n%s", db, err, out)
	}
	state := filepath.Join(t.TempDir(), "state")
	if out, err := d.run("cp", d.id+":"+work+"/state", state); err != nil {
		t.Fatalf("copy D1 state out: %v\n%s", err, out)
	}
	file := d1SQLiteFile(t, state)
	lite, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	lite.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = lite.Close() })
	return lite
}

// d1SQLiteFile finds the one SQLite database wrangler wrote below state (not
// miniflare's metadata).
func d1SQLiteFile(t *testing.T, state string) string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(state, func(path string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".sqlite") && ent.Name() != "metadata.sqlite" {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk D1 state: %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("D1 state has %d SQLite databases %v, want one", len(found), found)
	}
	return found[0]
}

// compareAllSQLiteRows compares every table and view of db between want (the
// sqlite3 restore) and got (the local D1 database): the same object names and,
// for each object, the same multiset of rows with every value.
func compareAllSQLiteRows(t *testing.T, db string, want, got *sql.DB) {
	t.Helper()
	wantObjects := sqliteObjects(t, want)
	gotObjects := sqliteObjects(t, got)
	if !reflect.DeepEqual(gotObjects, wantObjects) {
		t.Errorf("%s: objects differ\nsqlite: %q\nd1:     %q", db, wantObjects, gotObjects)
	}
	for _, obj := range wantObjects {
		_, name, ok := strings.Cut(obj, " ")
		if !ok {
			t.Fatalf("bad object %q", obj)
		}
		q := "SELECT * FROM " + quoteSQLiteIdent(name)
		wantRows := sqliteRows(t, want, q)
		gotRows := sqliteRows(t, got, q)
		if reflect.DeepEqual(gotRows, wantRows) {
			continue
		}
		t.Errorf("%s / %s: rows differ (sqlite %d, d1 %d)", db, name, len(wantRows), len(gotRows))
		for i := 0; i < len(wantRows) && i < len(gotRows); i++ {
			if wantRows[i] != gotRows[i] {
				t.Errorf("  first differing row %d:\n    sqlite: %s\n    d1:     %s",
					i, clipSQLRow(wantRows[i]), clipSQLRow(gotRows[i]))
				break
			}
		}
	}
}

// sqliteObjects returns "type name" for every table and view of db in a fixed
// order.
func sqliteObjects(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query("SELECT type, name FROM sqlite_master" +
		" WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%' ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			t.Fatal(err)
		}
		out = append(out, typ+" "+name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// sqliteRows returns every row of query, rendered as one sorted line per row.
func sqliteRows(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		dest := make([]any, len(cols))
		for i := range vals {
			dest[i] = &vals[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = sqliteCellText(v)
		}
		out = append(out, strings.Join(parts, ","))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// sqliteCellText renders one value of SQLite so that values of different
// storage classes stay distinct and the same value gives the same text.
func sqliteCellText(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case int64:
		return "i:" + strconv.FormatInt(x, 10)
	case float64:
		return "f:" + strconv.FormatFloat(x, 'g', -1, 64)
	case string:
		return "s:" + strconv.Quote(x)
	case []byte:
		return "b:" + hex.EncodeToString(x)
	default:
		return fmt.Sprintf("%T:%v", x, x)
	}
}

func quoteSQLiteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// clipSQLRow shortens a row for an error message.
func clipSQLRow(row string) string {
	const max = 200
	if len(row) <= max {
		return row
	}
	return row[:max] + "...(" + strconv.Itoa(len(row)) + " bytes)"
}
