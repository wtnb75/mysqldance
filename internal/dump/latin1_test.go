package dump

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/writer"
)

func (e *env) latin1Fixture(t *testing.T) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, a VARCHAR(10) CHARACTER SET latin1, b VARCHAR(10) CHARACTER SET utf8mb4)",
		"INSERT INTO t VALUES (1, 'x', 'y')",
	)
	return db
}

// latin1UTF8Fixture is the table of design 14.2 without the rows that are not
// UTF-8 (ids 4, 6 and 7): "s" holds UTF-8 in a latin1 column, and "l" holds the
// same bytes but is not named by a spec.
func (e *env) latin1UTF8Fixture(t *testing.T) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(50) CHARACTER SET latin1, l VARCHAR(50) CHARACTER SET latin1)",
		"INSERT INTO t VALUES (1, 0x68656C6C6F, 0x68656C6C6F), (2, 0xE38182E38184E38186, 0xE38182E38184E38186),"+
			" (3, 0xC3A9, 0xC3A9), (5, 0xF09F9880, 0xF09F9880), (8, NULL, NULL)",
	)
	return db
}

func latin1Writers() map[string]func() writer.Writer {
	return map[string]func() writer.Writer{
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	}
}

// With --target sqlite or postgres, the column named by a spec is written as the
// UTF-8 it holds, a column that is not named stays as the server converts it, and
// the output is the same on every run (B-126).
func TestLatin1AsUTF8WritesUTF8(t *testing.T) {
	e := newEnv(t)
	db := e.latin1UTF8Fixture(t)
	for name, mk := range latin1Writers() {
		t.Run(name, func(t *testing.T) {
			run := func(specs ...string) map[string]string {
				dir := t.TempDir()
				err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Writer: mk(), Latin1AsUTF8: specs})
				if err != nil {
					t.Fatalf("Run with %q: %v", specs, err)
				}
				return readFiles(t, dir)
			}
			plain := run()
			got := run(db + ".t.s")
			dataFile := sqlFileWithInsert(got)
			data := got[dataFile]
			for file, text := range got {
				if file != dataFile && text != plain[file] {
					t.Errorf("%s changed, but only the data of a column should", file)
				}
			}
			for _, want := range []string{"'hello'", "'あいう'", "'é'", "'😀'", "NULL"} {
				if !strings.Contains(data, want) {
					t.Errorf("the data lacks %s:\n%s", want, data)
				}
			}
			// "l" is not named: it is still what the server converts (design 14.2).
			if !strings.Contains(data, "ã") {
				t.Errorf("the column that is not named changed:\n%s", data)
			}
			if plainData := plain[sqlFileWithInsert(plain)]; plainData == data {
				t.Error("the dump with a spec equals the plain dump")
			}
			if !reflect.DeepEqual(got, run(db+".t.s")) {
				t.Error("two runs with the same spec differ")
			}
			if !reflect.DeepEqual(got, run(db+".t.s", db+".*.s")) {
				t.Error("a repeated column changed the output")
			}
			// "*.*.*" names the same two latin1 columns as "s" and "l" together.
			both := run("*.*.*")
			if strings.Contains(both[sqlFileWithInsert(both)], "ã") {
				t.Error("*.*.* left a column unconverted")
			}
		})
	}
}

func sqlFileWithInsert(files map[string]string) string {
	for name, text := range files {
		if strings.Contains(text, "INSERT") {
			return name
		}
	}
	return ""
}

// A value that is not UTF-8 stops the run, names the table, the column and the key
// of the row but not the value, and leaves the output directory as it was (B-126).
func TestLatin1AsUTF8InvalidValueStopsTheRun(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(50) CHARACTER SET latin1)",
		"INSERT INTO t VALUES (1, 0x68656C6C6F), (2, 0xE38182E38184E38186), (4, 0x61E38182E9), (7, 0x8093)",
	)
	for name, mk := range latin1Writers() {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Writer: mk(), Latin1AsUTF8: []string{db + ".t.s"}})
			if err == nil {
				t.Fatal("the run did not stop")
			}
			for _, want := range []string{"`t`", "`s`", "`id`=4", "UTF-8", "but --latin1-as-utf8 reads the column as UTF-8"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if strings.Contains(strings.ToUpper(err.Error()), "E38182") || strings.Contains(err.Error(), "あ") {
				t.Errorf("error carries the value: %v", err)
			}
			// The lock file is the run's own; nothing else may be left.
			entries, _ := os.ReadDir(dir)
			for _, en := range entries {
				if en.Name() != lockFileName {
					t.Errorf("the failed run left %s in the output directory", en.Name())
				}
			}
		})
	}
}

// A flagged column is UTF-8 text to the masks: a rule whose value has a character
// outside ASCII is accepted for it, as for a utf8mb4 column, and the rule sees the
// converted value (B-126).
func TestLatin1AsUTF8MaskSeesUTF8(t *testing.T) {
	e := newEnv(t)
	db := e.latin1UTF8Fixture(t)
	src := fmt.Sprintf("version: 1\nrules:\n  %s.t.s:\n    use: fixed\n    value: \"あ\"\n", db)
	rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	err = Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Mask: rules,
		Writer: writer.NewSQLite(datafile.Options{}), Latin1AsUTF8: []string{db + ".t.s"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	files := readFiles(t, dir)
	if data := files[sqlFileWithInsert(files)]; !strings.Contains(data, "'あ'") {
		t.Errorf("the masked value is not in the data:\n%s", data)
	}
}

// The restored PostgreSQL column holds the characters, not the bytes the server
// converted (B-126).
func TestPostgresLatin1AsUTF8RoundTrip(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := e.latin1UTF8Fixture(t)
	dir := t.TempDir()
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
		Writer: writer.NewPostgres(datafile.Options{}), Latin1AsUTF8: []string{db + ".t.s"}})
	if err != nil {
		t.Fatal(err)
	}
	pg.restore(t, dir)
	got := pgCells(t, pg.connect(t), db, "SELECT id::text, s, encode(convert_to(s, 'UTF8'), 'hex') FROM t ORDER BY t.id")
	want := []string{
		`"1","hello","68656c6c6f"`,
		`"2","あいう","e38182e38184e38186"`,
		`"3","é","c3a9"`,
		`"5","😀","f09f9880"`,
		`"8",NULL,NULL`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("restored rows:\n%q\nwant\n%q", got, want)
	}
}

// A latin1 column read as UTF-8 can hold characters of four bytes, so the size
// of a prefix index on it is counted as for utf8mb4 (B-251).
func TestPostgresLatin1AsUTF8PrefixIndex(t *testing.T) {
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "index prefixes over 767 bytes")
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, body TEXT CHARACTER SET latin1, UNIQUE KEY u (body(897)))",
		fmt.Sprintf("INSERT INTO t VALUES (1, 0x%X)", pgIncompressible(1000, prefixEmoji)),
	)
	dir := t.TempDir()
	var log bytes.Buffer
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log),
		Writer: writer.NewPostgres(datafile.Options{}), Latin1AsUTF8: []string{db + ".t.body"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "is not output") {
		t.Errorf("no warning about the index that is left out:\n%s", log.String())
	}
	pg.restore(t, dir)
	got := pgCells(t, pg.connect(t), db, "SELECT length(body)::text FROM t")
	if want := []string{`"1000"`}; !reflect.DeepEqual(got, want) {
		t.Errorf("restored lengths = %q, want %q", got, want)
	}
}

func TestLatin1AsUTF8BadSpecTouchesNothing(t *testing.T) {
	e := newEnv(t)
	db := e.latin1Fixture(t)
	for _, tt := range []struct{ spec, want string }{
		{db + ".t.b", "not latin1"},
		{db + ".t.id", "not latin1"},
		{db + ".t.nope", "matches no column"},
		{db + ".nope.a", "matches no column"},
		{"nodb.t.a", "matches no column"},
		{"*.*.b", "no latin1 column"},
		{"a.b", "DB.TABLE.COLUMN"},
	} {
		dir := filepath.Join(t.TempDir(), "out")
		// A target other than MySQL: that one refuses the flag before it looks at the specs.
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
			Writer: writer.NewSQLite(datafile.Options{}), Latin1AsUTF8: []string{tt.spec}})
		if err == nil || !strings.Contains(err.Error(), tt.spec) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("--latin1-as-utf8 %q: err = %v, want an error naming it and saying %q", tt.spec, err, tt.want)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("--latin1-as-utf8 %q: the output directory was created (stat err = %v)", tt.spec, err)
		}
	}
}
