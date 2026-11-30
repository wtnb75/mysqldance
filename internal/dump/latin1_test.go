package dump

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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

// A spec that names latin1 columns is accepted and, until the values are read
// differently (B-126), changes nothing in the output.
func TestLatin1AsUTF8ChangesNothingYet(t *testing.T) {
	e := newEnv(t)
	db := e.latin1Fixture(t)
	plain := t.TempDir()
	e.dump(t, plain, db)
	for _, specs := range [][]string{{db + ".t.a"}, {"*.*.*"}, {db + ".t.*", db + ".*.a"}} {
		dir := t.TempDir()
		var log bytes.Buffer
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Latin1AsUTF8: specs, Log: testLogger(&log)})
		if err != nil {
			t.Fatalf("Run with %q: %v", specs, err)
		}
		// The flag is a no-op until B-126, and the run says so.
		if !strings.Contains(log.String(), "--latin1-as-utf8 only checks its specs") {
			t.Errorf("--latin1-as-utf8 %q: no warning that the values are not read yet:\n%s", specs, log.String())
		}
		if a, b := readFiles(t, dir), readFiles(t, plain); !reflect.DeepEqual(a, b) {
			t.Errorf("a dump with --latin1-as-utf8 %q differs from the plain dump", specs)
		}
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
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Latin1AsUTF8: []string{tt.spec}})
		if err == nil || !strings.Contains(err.Error(), tt.spec) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("--latin1-as-utf8 %q: err = %v, want an error naming it and saying %q", tt.spec, err, tt.want)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("--latin1-as-utf8 %q: the output directory was created (stat err = %v)", tt.spec, err)
		}
	}
}
