package dump

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/sqlvalue"
)

// Integration tests of --compress gzip (B-160).

// gzipFixture creates a database whose dump has a schema file, split data files,
// a views file and a triggers file.
func (e *env) gzipFixture(t *testing.T) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	// MySQL 5.5 has no fractional seconds; they are not what these tests check.
	atType, atValue := "DATETIME(6)", "2026-01-02 03:04:05.000006"
	if e.isMySQL55(t) {
		atType, atValue = "DATETIME", "2026-01-02 03:04:05"
	}
	e.exec(t,
		"CREATE TABLE items (id INT PRIMARY KEY, note TEXT, bin BLOB, at "+atType+", big BIGINT UNSIGNED, price DECIMAL(20,4))",
		"CREATE TABLE empty_one (id INT PRIMARY KEY)",
		"INSERT INTO items VALUES (1, 'one', X'00FF41', '"+atValue+"', 18446744073709551615, -1.5000),"+
			" (2, '日本語 😀\\nit''s \\\\ ok', '', NULL, 0, 1234567890123456.0001), (3, NULL, NULL, NULL, NULL, NULL)",
		"INSERT INTO items (id, note) SELECT id + 10, note FROM items",
		"INSERT INTO items (id, note) SELECT id + 100, note FROM items",
		"CREATE VIEW noted AS SELECT id, note FROM items WHERE note IS NOT NULL",
		"CREATE TRIGGER items_bi BEFORE INSERT ON items FOR EACH ROW SET NEW.note = COALESCE(NEW.note, 'x')",
	)
	return db
}

func (e *env) dumpWith(t *testing.T, dir, db string, gz bool) {
	t.Helper()
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Gzip: gz,
		Data: datafile.Options{RowsPerInsert: 3, MaxInsertBytes: 1 << 20, RowsPerFile: 4}}
	if err := Run(context.Background(), opt); err != nil {
		t.Fatalf("Run(gzip %v): %v", gz, err)
	}
}

func sortedNames(files map[string]string) []string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// The files of a gzip run decompress to the files of a plain run, byte for byte,
// two gzip runs give the same compressed bytes, and switching --compress leaves
// no file of the other form behind.
func TestGzipDumpMatchesPlainDump(t *testing.T) {
	e := newEnv(t)
	db := e.gzipFixture(t)
	dir, again := t.TempDir(), t.TempDir()
	// Neither is a file of this tool, so both must survive the switches.
	keep := map[string]string{"notes.gz": "keep\n", db + ".00-schema.sql.gz.bak": "keep\n"}
	writeAll(t, dir, keep)
	dumped := func() map[string]string {
		files := readFiles(t, dir)
		for name, body := range keep {
			if files[name] != body {
				t.Errorf("unrelated file %s was touched: %q", name, files[name])
			}
			delete(files, name)
		}
		return files
	}

	e.dumpWith(t, dir, db, false)
	plain := dumped()
	split := slices.ContainsFunc(sortedNames(plain), func(n string) bool { return strings.HasSuffix(n, ".0001.sql") })
	if !split || plain[naming.ViewsFile(db)] == "" || plain[naming.TriggersFile(db)] == "" {
		t.Fatalf("fixture: files = %q", sortedNames(plain))
	}

	e.dumpWith(t, dir, db, true)
	compressed := dumped()
	var want []string
	for _, n := range sortedNames(plain) {
		want = append(want, n+".gz")
	}
	if got := sortedNames(compressed); !slices.Equal(got, want) {
		t.Fatalf("gzip files = %q, want %q", got, want)
	}
	for name, data := range compressed {
		if got := gunzipBytes(t, []byte(data)); got != plain[strings.TrimSuffix(name, ".gz")] {
			t.Errorf("%s does not decompress to the plain file:\n%q", name, got)
		}
	}

	e.dumpWith(t, again, db, true)
	if got := readFiles(t, again); !reflect.DeepEqual(got, compressed) {
		t.Error("two gzip dumps of the same data differ")
	}

	e.dumpWith(t, dir, db, false)
	if got := dumped(); !reflect.DeepEqual(got, plain) {
		t.Errorf("after switching back, files = %q", sortedNames(got))
	}
}

func TestGzipWriteFailureKeepsPreviousDump(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	db := e.threeTables(t)
	dir := t.TempDir()
	e.dumpWith(t, dir, db, true)
	before := readFiles(t, dir)

	e.exec(t, "INSERT INTO a VALUES (10)")
	fail := failOn(filepath.Join(dir, naming.DataFile(db, "b")+".gz"))
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Gzip: true, FileWriter: fail})
	if err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("Run = %v, want the injected write failure", err)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("previous dump changed after a failed run: %q", sortedNames(after))
	}
}

// The *.sql.gz files restore the way the image's entrypoint reads
// /docker-entrypoint-initdb.d: in name order, each piped through the image's own
// gunzip into the client. The container is that of MYSQLDANCE_TEST_GZIP_CONTAINER
// (MariaDB, where the other client tests do not run), else of
// MYSQLDANCE_TEST_CONTAINER. Without either they are decompressed here and run
// over a connection, which checks the contents but not the image's tools.
func TestGzipDumpRestores(t *testing.T) {
	e := newEnv(t)
	db := e.gzipFixture(t)
	contents, triggers := e.contents(t, db), e.triggerDefs(t, db)
	dir := t.TempDir()
	e.dumpWith(t, dir, db, true)
	files := readFiles(t, dir)

	e.exec(t, "DROP DATABASE "+sqlvalue.QuoteIdent(db))
	if container := cmp.Or(os.Getenv("MYSQLDANCE_TEST_GZIP_CONTAINER"), os.Getenv("MYSQLDANCE_TEST_CONTAINER")); container != "" {
		for _, name := range sortedNames(files) {
			if err := runGzipMySQLCLI(container, e.mc.User, e.mc.Passwd, strings.NewReader(files[name])); err != nil {
				t.Fatalf("restore %s: %v", name, err)
			}
		}
	} else {
		plain := t.TempDir()
		for name, data := range files {
			writeAll(t, plain, map[string]string{strings.TrimSuffix(name, ".gz"): gunzipBytes(t, []byte(data))})
		}
		e.restore(t, plain)
	}

	if got := e.contents(t, db); !reflect.DeepEqual(got, contents) {
		t.Errorf("rows differ after restore\nbefore: %q\nafter:  %q", contents, got)
	}
	if got := e.triggerDefs(t, db); !reflect.DeepEqual(got, triggers) {
		t.Errorf("triggers differ after restore\nbefore: %q\nafter:  %q", triggers, got)
	}
}

// runGzipMySQLCLI is runMySQLCLI for a gzip stream, decompressed in the
// container as the entrypoint does.
func runGzipMySQLCLI(container, user, password string, compressed io.Reader) error {
	cmd := exec.Command("docker", "exec", "-i", "-e", "MYSQL_PWD="+password, container,
		"bash", "-c", `set -o pipefail; gunzip -c | "$(command -v mariadb || command -v mysql)" -u"$0" --default-character-set=utf8mb4`, user)
	cmd.Stdin = compressed
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || stderr.Len() > 0 {
		return fmt.Errorf("gunzip | mysql: %v\nstderr: %s", err, stderr.String())
	}
	return nil
}
