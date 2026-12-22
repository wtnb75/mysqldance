package dump

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// requireVector skips the test unless the test server is MySQL 9, the only one
// of the tested servers that has VECTOR (B-242). It asks the version, so that a
// failing CREATE TABLE on such a server stays a failure.
func (e *env) requireVector(t *testing.T) {
	t.Helper()
	if !strings.HasPrefix(e.serverVersion(t), "9.") {
		t.Skip("MySQL 9 only: VECTOR")
	}
}

// vectorFixture creates tables with VECTOR columns: with and without a
// dimension, with NULL, and one without a key that has equal rows.
func vectorFixture(t *testing.T, e *env) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE fixed_dim (id INT NOT NULL PRIMARY KEY, v VECTOR(3))",
		"CREATE TABLE no_dim (id INT NOT NULL PRIMARY KEY, v VECTOR)",
		"CREATE TABLE nokey (v VECTOR(3))",
		"INSERT INTO fixed_dim VALUES (1, STRING_TO_VECTOR('[1.5,2.5,3.5]')), (2, STRING_TO_VECTOR('[0,-1,1e38]')), (3, NULL)",
		"INSERT INTO no_dim VALUES (1, STRING_TO_VECTOR('[1]')), (2, STRING_TO_VECTOR('[1,2,3,4,5]')), (3, NULL)",
		"INSERT INTO nokey VALUES (STRING_TO_VECTOR('[1.5,2.5,3.5]')), (STRING_TO_VECTOR('[1.5,2.5,3.5]')), (NULL)",
	)
	return db
}

func (e *env) vectorHex(t *testing.T, db string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range []string{"fixed_dim", "no_dim", "nokey"} {
		out[table] = queryRows(t, e, "SELECT HEX(v) FROM "+sqlvalue.QuoteIdent(db)+"."+table+" ORDER BY HEX(v)")
	}
	return out
}

func TestVectorRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.requireVector(t)
	db := vectorFixture(t, e)

	dir := t.TempDir()
	e.dump(t, dir, db)
	data := readFiles(t, dir)[naming.DataFile(db, "fixed_dim")]
	if want := "0x0000C03F0000204000006040"; !strings.Contains(data, want) {
		t.Errorf("the data file lacks %s:\n%s", want, data)
	}

	before := e.vectorHex(t, db)
	e.roundTrip(t, dir, db)
	if after := e.vectorHex(t, db); !reflect.DeepEqual(after, before) {
		t.Errorf("HEX(v) differs after restore\nbefore: %q\nafter:  %q", before, after)
	}
}

// VECTOR has no counterpart in SQLite or PostgreSQL: the dump stops and says so.
func TestVectorHasNoCounterpart(t *testing.T) {
	e := newEnv(t)
	e.requireVector(t)
	db := vectorFixture(t, e)

	for _, c := range []struct {
		w    writer.Writer
		want string
	}{
		{writer.NewSQLite(datafile.Options{}), "has no SQLite counterpart"},
		{writer.NewPostgres(datafile.Options{}), "has no PostgreSQL counterpart"},
	} {
		var log bytes.Buffer
		err := Run(context.Background(), Options{
			Source: e.cfg, DBs: []string{db}, OutDir: t.TempDir(), Log: testLogger(&log), Writer: c.w,
		})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Run = %v, want an error that %s", err, c.want)
		}
	}
}
