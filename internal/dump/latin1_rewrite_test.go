package dump

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// rewriteSupported reports whether the test server is a MySQL 8.0 or 8.4, the
// servers on which --latin1-as-utf8 works with --target mysql (B-127).
func (e *env) rewriteSupported(t *testing.T) bool {
	t.Helper()
	v := strings.ToLower(e.serverVersion(t))
	if strings.Contains(v, "mariadb") || strings.Contains(v, "tidb") {
		return false
	}
	return strings.HasPrefix(v, "8.0.") || strings.HasPrefix(v, "8.4.")
}

// rowsOf runs query on the admin connection and returns each row as its columns
// joined with ",".
func (e *env) rowsOf(t *testing.T, query string, args ...any) []string {
	t.Helper()
	rows, err := e.admin.QueryContext(context.Background(), query, args...)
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
		cells := make([]*string, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cells {
			ptrs[i] = &cells[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(cells))
		for i, c := range cells {
			if c == nil {
				parts[i] = "NULL"
			} else {
				parts[i] = *c
			}
		}
		out = append(out, strings.Join(parts, ","))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// restoreTarget returns the server a dump of db is restored into: the one of
// MYSQLDANCE_TEST_RESTORE_DSN, else this one, from which db is dropped first (a
// table of the old database would otherwise stay while the new ones are created,
// and a foreign key between a latin1 and a utf8mb4 column is refused).
func (e *env) restoreTarget(t *testing.T, db string) *env {
	t.Helper()
	target := restoreServer(t)
	if target == nil {
		target = e
		e.exec(t, "DROP DATABASE `"+db+"`")
	}
	target.createdByDump(t, db)
	return target
}

// Other servers are refused before the output directory is touched; MySQL 8.0 and
// 8.4 take the flag (B-127, design 14.8).
func TestLatin1AsUTF8MySQLTargetNeedsMySQL80Or84(t *testing.T) {
	e := newEnv(t)
	if e.rewriteSupported(t) {
		t.Skip("this server takes --latin1-as-utf8 with --target mysql")
	}
	db := e.latin1Fixture(t)
	dir := filepath.Join(t.TempDir(), "out")
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Latin1AsUTF8: []string{db + ".t.a"}})
	if err == nil || !strings.Contains(err.Error(), "MySQL 8.0 and 8.4") {
		t.Errorf("err = %v, want one that names MySQL 8.0 and 8.4", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the output directory was touched (stat err = %v)", err)
	}
}

// The three forms of a latin1 column line of SHOW CREATE TABLE (nothing, COLLATE
// only, CHARACTER SET and COLLATE) all become utf8mb4, with the collation of design
// 14.5; the values restore as the UTF-8 bytes they were; a latin1 column that is not
// named keeps its declaration and its bytes (B-127).
func TestLatin1AsUTF8MySQLRewritesTheSchemaAndRestores(t *testing.T) {
	e := newEnv(t)
	if !e.rewriteSupported(t) {
		t.Skip("--latin1-as-utf8 with --target mysql is for MySQL 8.0 and 8.4")
	}
	db := uniqueName(t)
	e.createDB(t, db)
	const bytesOf = "0xE38182E38184E38186" // "あいう" as UTF-8
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY,"+
			" s1 VARCHAR(50),"+
			" s2 VARCHAR(50) COLLATE latin1_bin,"+
			" s3 VARCHAR(50) CHARACTER SET latin1 COLLATE latin1_general_ci,"+
			" l VARCHAR(50)) DEFAULT CHARSET=latin1",
		"INSERT INTO t VALUES (1, "+bytesOf+", "+bytesOf+", "+bytesOf+", "+bytesOf+"), (2, 0xC3A9, 0xC3A9, 0xC3A9, 0xE9), (3, NULL, NULL, NULL, NULL)",
	)
	dir := t.TempDir()
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
		Latin1AsUTF8: []string{db + ".t.s1", db + ".t.s2", db + ".t.s3"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	target := e.restoreTarget(t, db)
	target.restore(t, dir)

	got := target.rowsOf(t, "SELECT id, HEX(s1), HEX(s2), HEX(s3), HEX(l) FROM "+"`"+db+"`.t ORDER BY id")
	want := []string{
		"1,E38182E38184E38186,E38182E38184E38186,E38182E38184E38186,E38182E38184E38186",
		"2,C3A9,C3A9,C3A9,E9",
		"3,NULL,NULL,NULL,NULL",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("restored rows:\n%q\nwant\n%q", got, want)
	}
	cols := target.rowsOf(t, "SELECT COLUMN_NAME, CHARACTER_SET_NAME, COLLATION_NAME FROM information_schema.COLUMNS"+
		" WHERE TABLE_SCHEMA = ? AND TABLE_NAME = 't' AND COLUMN_NAME <> 'id' ORDER BY ORDINAL_POSITION", db)
	wantCols := []string{
		"s1,utf8mb4,utf8mb4_general_ci",
		"s2,utf8mb4,utf8mb4_bin",
		"s3,utf8mb4,utf8mb4_general_ci",
		"l,latin1,latin1_swedish_ci",
	}
	if !reflect.DeepEqual(cols, wantCols) {
		t.Errorf("restored columns:\n%q\nwant\n%q", cols, wantCols)
	}
}

// Whatever the rewrite cannot carry over is an error before the output directory is
// touched, and the message never holds a value (B-127).
func TestLatin1AsUTF8MySQLRefusesWhatTheRewriteWouldChange(t *testing.T) {
	e := newEnv(t)
	if !e.rewriteSupported(t) {
		t.Skip("--latin1-as-utf8 with --target mysql is for MySQL 8.0 and 8.4")
	}
	for _, tt := range []struct {
		name, ddl, spec, want string
	}{
		{"collation without a counterpart", "a VARCHAR(10) CHARACTER SET latin1 COLLATE latin1_german1_ci", "a", "latin1_german1_ci"},
		{"non-ASCII default", "a VARCHAR(10) CHARACTER SET latin1 DEFAULT 'é'", "a", "DEFAULT"},
		{"non-ASCII comment", "a VARCHAR(10) CHARACTER SET latin1 COMMENT 'é'", "a", "COMMENT"},
		{"non-ASCII enum member", "a ENUM('x','é') CHARACTER SET latin1", "a", "ENUM"},
		{"non-ASCII set member", "a SET('x','é') CHARACTER SET latin1", "a", "SET"},
		{"generated column reads it", "a VARCHAR(10) CHARACTER SET latin1, g VARCHAR(20) CHARACTER SET latin1 AS (CONCAT(a, '!')) STORED", "a", "generated column"},
		{"generated column reads it through another", "a VARCHAR(10) CHARACTER SET latin1, h VARCHAR(20) CHARACTER SET utf8mb4 AS (CONCAT(a, '!')) VIRTUAL," +
			" g VARCHAR(30) CHARACTER SET latin1 AS (CONCAT(h, '?')) STORED", "a", "generated column"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := uniqueName(t)
			e.createDB(t, db)
			e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, "+tt.ddl+") DEFAULT CHARSET=latin1")
			dir := filepath.Join(t.TempDir(), "out")
			err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Latin1AsUTF8: []string{db + ".t." + tt.spec}})
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "--latin1-as-utf8") {
				t.Fatalf("err = %v, want one naming --latin1-as-utf8 and %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "é") {
				t.Errorf("the message holds the value: %v", err)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("the output directory was touched (stat err = %v)", err)
			}
		})
	}
}

func (e *env) latin1ForeignKeyFixture(t *testing.T) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (code VARCHAR(10) CHARACTER SET latin1 COLLATE latin1_bin PRIMARY KEY) DEFAULT CHARSET=latin1",
		"CREATE TABLE child (id INT PRIMARY KEY, code VARCHAR(10) CHARACTER SET latin1 COLLATE latin1_bin,"+
			" CONSTRAINT fk_child FOREIGN KEY (code) REFERENCES parent (code)) DEFAULT CHARSET=latin1",
		"INSERT INTO parent VALUES (0xE38182), ('x')",
		"INSERT INTO child VALUES (1, 0xE38182), (2, 'x')",
	)
	return db
}

// A foreign key whose two columns are not both rewritten, or whose parent is not in
// the dump, is an error; naming both sides dumps and restores (B-127).
func TestLatin1AsUTF8MySQLForeignKeys(t *testing.T) {
	e := newEnv(t)
	if !e.rewriteSupported(t) {
		t.Skip("--latin1-as-utf8 with --target mysql is for MySQL 8.0 and 8.4")
	}
	db := e.latin1ForeignKeyFixture(t)
	for _, tt := range []struct {
		name    string
		specs   []string
		exclude []string
	}{
		{"child only", []string{db + ".child.code"}, nil},
		{"parent only", []string{db + ".parent.code"}, nil},
		{"parent left out", []string{db + ".child.code"}, []string{db + ".parent"}},
	} {
		dir := filepath.Join(t.TempDir(), "out")
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Latin1AsUTF8: tt.specs, ExcludeTables: tt.exclude})
		if err == nil || !strings.Contains(err.Error(), "fk_child") {
			t.Errorf("%s: err = %v, want one naming fk_child", tt.name, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the output directory was touched (stat err = %v)", tt.name, err)
		}
	}

	dir := t.TempDir()
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
		Latin1AsUTF8: []string{db + ".parent.code", db + ".child.code"}})
	if err != nil {
		t.Fatalf("both sides: %v", err)
	}
	target := e.restoreTarget(t, db)
	target.restore(t, dir)
	got := target.rowsOf(t, "SELECT id, HEX(code) FROM `"+db+"`.child ORDER BY id")
	if want := []string{"1,E38182", "2,78"}; !reflect.DeepEqual(got, want) {
		t.Errorf("restored child rows %q, want %q", got, want)
	}
}
