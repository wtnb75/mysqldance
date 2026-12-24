package dump

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mysqldance/internal/datafile"
)

// A view that uses an integer column as a condition is not output, and the
// others are restored by a real PostgreSQL (design section 21). The views use
// only IF and CASE, which every server stores with the column as it is.
func TestPostgresViewCondition(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE u (id INT NOT NULL PRIMARY KEY, n INT NOT NULL, flag TINYINT(1) NOT NULL)",
		"INSERT INTO u VALUES (1, 0, 1), (2, 5, 0), (3, 1, 1)",
		"CREATE VIEW if_int AS SELECT id, IF(n, 1, 0) AS v FROM u",
		"CREATE VIEW case_int AS SELECT id, CASE WHEN n THEN 1 ELSE 0 END AS v FROM u",
		"CREATE VIEW if_flag AS SELECT id, IF(flag, 1, 0) AS v FROM u",
		"CREATE VIEW case_flag AS SELECT id, CASE WHEN flag THEN 1 ELSE 0 END AS v FROM u",
		"CREATE VIEW case_simple AS SELECT id, CASE n WHEN 5 THEN 1 ELSE 0 END AS v FROM u",
	)

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, name := range []string{"if_int", "case_int"} {
		want := "view `" + name + "` is not output: the column `n`, which is not boolean, is used as a condition"
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"case_flag"`, `"case_simple"`, `"if_flag"`}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	for _, view := range []string{"case_flag", "case_simple", "if_flag"} {
		want := cells(t, my, "SELECT id,v FROM `"+db+"`.`"+view+"` ORDER BY id")
		got := pgCells(t, conn, db, "SELECT id::text, v::text FROM "+view+" ORDER BY id")
		if !reflect.DeepEqual(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", view, want, got)
		}
	}

	// The evidence for the refusal. CockroachDB's answers are not what was
	// decided on.
	if pg.cockroach {
		return
	}
	// pgCells has set search_path to the database's schema.
	_, err := conn.Exec(context.Background(), `CREATE VIEW raw_if_int AS select CASE WHEN "u"."n" THEN 1 ELSE 0 END AS "v" from "u"`)
	var pgErr *pgconn.PgError
	const datatypeMismatch = "42804"
	if !errors.As(err, &pgErr) || pgErr.Code != datatypeMismatch {
		t.Errorf("raw view: err = %v, want SQLSTATE %s", err, datatypeMismatch)
	}
}
