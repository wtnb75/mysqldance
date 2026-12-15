package dump

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/writer"
)

func (e *env) dumpWhere(t *testing.T, dir, db string, w writer.Writer, where ...string) (string, error) {
	t.Helper()
	var log bytes.Buffer
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Where: where, Writer: w})
	return log.String(), err
}

func whereFixture(t *testing.T, e *env) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(10))",
		"CREATE TABLE other (id INT PRIMARY KEY)",
		"INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g'),(8,'h'),(9,'i'),(10,'j'),(11,'k'),(12,'l')",
		"INSERT INTO other VALUES (1),(2),(3)",
	)
	return db
}

func TestWhereLimitsRowsOfOneTable(t *testing.T) {
	e := newEnv(t)
	db := whereFixture(t, e)
	full := t.TempDir()
	e.dump(t, full, db)
	dir := t.TempDir()
	log, err := e.dumpWhere(t, dir, db, nil, db+".t=id <= 10")
	if err != nil {
		t.Fatal(err)
	}
	files, fullFiles := readFiles(t, dir), readFiles(t, full)
	data := files[naming.DataFile(db, "t")]
	if strings.Contains(data, "(11,") || strings.Contains(data, "(12,") || !strings.Contains(data, "(10,") {
		t.Errorf("the data of t is not limited to ids up to 10:\n%s", data)
	}
	if n := strings.Count(data, "\n("); n != 10 {
		t.Errorf("data rows = %d, want 10", n)
	}
	// Everything else is as in the plain dump, schema included.
	for name, text := range fullFiles {
		if name != naming.DataFile(db, "t") && files[name] != text {
			t.Errorf("%s differs from the plain dump", name)
		}
	}
	if !strings.Contains(log, "table rows limited by --where") || !strings.Contains(log, "rows=10") {
		t.Errorf("log lacks the limited table:\n%s", log)
	}
	if strings.Contains(log, "id <= 10") {
		t.Errorf("log has the condition:\n%s", log)
	}
}

func TestWhereIsDeterministic(t *testing.T) {
	e := newEnv(t)
	db := whereFixture(t, e)
	a, b := t.TempDir(), t.TempDir()
	for _, d := range []string{a, b} {
		if _, err := e.dumpWhere(t, d, db, nil, db+".t=id NOT IN (1, 2)"); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(readFiles(t, a), readFiles(t, b)) {
		t.Error("two runs differ")
	}
}

func TestWhereBadSpecKeepsThePreviousDump(t *testing.T) {
	e := newEnv(t)
	db := whereFixture(t, e)
	dir := t.TempDir()
	e.dump(t, dir, db)
	before := readFiles(t, dir)
	for _, where := range [][]string{
		{db + ".t=id <= SECRET ==="},
		{db + ".t=SECRET_COLUMN = 1"},
		{db + ".nope=SECRET = 1"},
		{db + ".t=id = 1", db + ".t=id = 2"},
	} {
		_, err := e.dumpWhere(t, dir, db, nil, where...)
		if err == nil {
			t.Errorf("%q: no error", where)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "id = ") {
			t.Errorf("%q: error has the condition: %v", where, err)
		}
		if !strings.Contains(err.Error(), db+".") {
			t.Errorf("%q: error does not name the table: %v", where, err)
		}
		if !reflect.DeepEqual(readFiles(t, dir), before) {
			t.Errorf("%q: the earlier dump changed", where)
		}
	}
	// A table that is excluded.
	var log bytes.Buffer
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log),
		ExcludeTables: []string{db + ".t"}, Where: []string{db + ".t=SECRET = 1"}})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("excluded: err = %v", err)
	}
	if !reflect.DeepEqual(readFiles(t, dir), before) {
		t.Error("excluded: the earlier dump changed")
	}
	if _, err := os.Stat(filepath.Join(dir, naming.DataFile(db, "t"))); err != nil {
		t.Error(err)
	}
}

func TestWhereWithSQLiteAndPostgres(t *testing.T) {
	e := newEnv(t)
	db := whereFixture(t, e)
	for name, w := range map[string]writer.Writer{
		"sqlite":   writer.NewSQLite(datafile.Options{}),
		"postgres": writer.NewPostgres(datafile.Options{}),
	} {
		dir := t.TempDir()
		if _, err := e.dumpWhere(t, dir, db, w, db+".t=id <= 3"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var data string
		for _, text := range readFiles(t, dir) {
			data += text
		}
		// The three rows are there once each, and none of the others is.
		bad := false
		for i, v := range "abcdefghijkl" {
			n := strings.Count(data, "'"+string(v)+"'")
			if (i < 3 && n != 1) || (i >= 3 && n != 0) {
				bad = true
			}
		}
		if bad {
			t.Errorf("%s: rows not limited to 3:\n%s", name, data)
		}
	}
}
