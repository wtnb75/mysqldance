package dump

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mysqldance/internal/datafile"
)

// A boolean column (TINYINT(1)) read through another view is judged like the
// column of the table: a view that uses it as a number is not output, and the
// others are restored by a real PostgreSQL (design section 21).
func TestPostgresViewThroughView(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, flag TINYINT(1) NOT NULL, ok TINYINT(1) NOT NULL)",
		"INSERT INTO t VALUES (1, 10, 1, 1), (2, 20, 0, 1), (3, 30, 0, 0)",
		// The readers sort before the views they read.
		"CREATE VIEW z_base AS SELECT id, flag AS active, a + 1 AS nxt FROM t",
		"CREATE VIEW y_mid AS SELECT id, active AS yes FROM z_base",
		"CREATE VIEW v1 AS SELECT id FROM z_base WHERE active = 1",
		"CREATE VIEW v2 AS SELECT active + 1 AS v FROM z_base",
		"CREATE VIEW v3 AS SELECT id, active FROM z_base",
		"CREATE VIEW v4 AS SELECT SUM(active) AS v FROM z_base",
		// Written as MySQL prints WHERE active, which not every version does.
		"CREATE VIEW v5 AS SELECT id FROM z_base WHERE 0 <> active",
		"CREATE VIEW x1 AS SELECT x.active + 1 AS v FROM z_base x",
		"CREATE VIEW x2 AS SELECT id FROM y_mid WHERE yes = 1",
		"CREATE VIEW e1 AS SELECT id, nxt + 1 AS v FROM z_base WHERE nxt > 1",
		"CREATE VIEW e2 AS SELECT active AS v FROM z_base UNION ALL SELECT ok FROM t",
	)

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for name, column := range map[string]string{
		"v1": "active", "v2": "active", "v4": "active", "v5": "active", "x1": "active", "x2": "yes",
	} {
		if want := "view `" + name + "` is not output: the boolean column `" + column + "`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"e1"`, `"e2"`, `"v3"`, `"y_mid"`, `"z_base"`}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	// A boolean is read as 0 or 1, as MySQL has it.
	for _, c := range []struct{ view, columns, order string }{
		{"e1", "id,v", "id"}, {"e2", "v", "e2.v"}, {"v3", "id,active", "id"}, {"y_mid", "id,yes", "id"},
	} {
		columns := strings.Split(c.columns, ",")
		text := slices.Clone(columns)
		for i := range text {
			if text[i] == "v" && c.view == "e1" {
				text[i] += "::text"
			} else {
				text[i] += "::int::text"
			}
		}
		want := cells(t, my, "SELECT "+c.columns+" FROM `"+db+"`.`"+c.view+"` ORDER BY "+c.order)
		got := pgCells(t, conn, db, "SELECT "+strings.Join(text, ", ")+" FROM "+c.view+" ORDER BY "+c.order)
		if !reflect.DeepEqual(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", c.view, want, got)
		}
	}

	// The evidence for the refusals: PostgreSQL itself refuses the views as they
	// would be converted, on the views they read. CockroachDB's answers are not
	// what was decided on.
	if pg.cockroach {
		return
	}
	const undefinedOperator = "42883" // also an aggregate that does not exist
	// pgCells has set search_path to the database's schema.
	// These are not output either, though PostgreSQL accepts them.
	for i, expr := range []string{
		`"active" in (true, false)`,
		`"active" not in (select "ok" from "t")`,
		`"active" between false and true`,
		`coalesce("active", false)`,
		`nullif("active", false)`,
	} {
		if _, err := conn.Exec(context.Background(), fmt.Sprintf(`CREATE VIEW accepted_%d AS select %s AS "v" from "z_base"`, i, expr)); err != nil {
			t.Errorf("raw view with %s: %v", expr, err)
		}
	}
	for _, c := range []struct{ name, body string }{
		{"v1", `select "z_base"."id" AS "id" from "z_base" where ("z_base"."active" = 1)`},
		{"v2", `select ("z_base"."active" + 1) AS "v" from "z_base"`},
		{"v4", `select sum("z_base"."active") AS "v" from "z_base"`},
		{"v5", `select "z_base"."id" AS "id" from "z_base" where (0 <> "z_base"."active")`},
		{"x2", `select "y_mid"."id" AS "id" from "y_mid" where ("y_mid"."yes" = 1)`},
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != undefinedOperator {
			t.Errorf("raw view %s in schema %s: err = %v, want SQLSTATE %s", c.name, pgx.Identifier{db}.Sanitize(), err, undefinedOperator)
		}
	}
}
