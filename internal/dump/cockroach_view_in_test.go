package dump

import (
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
)

// --target cockroachdb leaves out a view with an IN list that CockroachDB
// cannot type, and the others restore there (B-296). The restore fails if a
// view that CockroachDB refuses is output.
func TestPostgresViewCockroachDBInTypes(t *testing.T) {
	if pgTarget() != source.TargetCockroachDB {
		t.Skip("MYSQLDANCE_TEST_PG_TARGET is not cockroachdb")
	}
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, i INT NOT NULL, big BIGINT NOT NULL, n DECIMAL(10,2) NOT NULL,"+
			" f DOUBLE NOT NULL, d DATE NOT NULL, dt DATETIME NOT NULL, s VARCHAR(10) NOT NULL, j JSON NOT NULL,"+
			" b BIT(8) NOT NULL, flag TINYINT(1) NOT NULL)",
		"INSERT INTO t VALUES (1, 1, 1, 1, 1, '2024-01-01', '2024-01-01 00:00:00', '1', '1', 1, 1)")

	accepted := []struct{ name, expr string }{
		{"a1", "i IN (big)"},
		{"a2", "i IN (i, n)"},
		{"a3", "n IN (n, f)"},
		{"a4", "n IN (1, 2.5)"},
		{"a5", "i IN (2.0, 3)"},
		{"a6", "d IN (dt)"},
		{"a7", "d IN ('2024-01-01', d)"},
		{"a8", "NULL IN (i, n)"},
	}
	refused := []struct{ name, expr string }{
		{"r1", "n IN (i, 1)"},
		{"r2", "f IN (n, 1)"},
		{"r3", "NULL IN (n, i)"},
		{"r4", "i IN (1, 2.5)"},
		{"r5", "dt IN (d, dt)"},
		{"r6", "s IN (j, s)"},
		{"r7", "s IN (1, 2)"},
		{"r8", "b IN (0, 1)"},
	}
	for _, v := range append(accepted, refused...) {
		e.exec(t, "CREATE VIEW "+v.name+" AS SELECT id, "+v.expr+" AS v FROM t")
	}
	// The types are kept through a view that passes the columns on.
	e.exec(t,
		"CREATE VIEW base AS SELECT id, i, n FROM t",
		"CREATE VIEW r9 AS SELECT id, NULL IN (n, i) AS v FROM base")

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, v := range append(refused, struct{ name, expr string }{name: "r9"}) {
		if want := "view `" + v.name + "` is not output: the IN list "; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	want := []string{`"a1"`, `"a2"`, `"a3"`, `"a4"`, `"a5"`, `"a6"`, `"a7"`, `"a8"`, `"base"`}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, want) {
		t.Errorf("views = %q, want %q\n%s", got, want, log)
	}
}
