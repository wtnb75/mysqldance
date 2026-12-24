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

// Views that mix a boolean column (TINYINT(1)) and an integer in a CASE, a
// UNION or a comparison are not output, and the others are restored by a real
// PostgreSQL (design section 21).
func TestPostgresViewMixedBoolean(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, flag TINYINT(1) NOT NULL, ok TINYINT(1) NOT NULL)",
		"INSERT INTO t VALUES (1, 10, 1, 1), (2, 20, 0, 1), (3, 30, 0, 0)",
		"CREATE TABLE u (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, flag INT NOT NULL)",
		"INSERT INTO u VALUES (1, 1, 1), (2, 5, 0)",
		"CREATE VIEW c1 AS SELECT id, CASE WHEN a > 15 THEN flag ELSE 1 END AS v FROM t",
		"CREATE VIEW c2 AS SELECT id, CASE WHEN a > 15 THEN 1 ELSE flag END AS v FROM t",
		"CREATE VIEW c3 AS SELECT id, CASE WHEN flag THEN 1 ELSE 0 END AS v FROM t",
		"CREATE VIEW c4 AS SELECT id, CASE WHEN a > 15 THEN flag ELSE ok END AS v FROM t",
		"CREATE VIEW u1 AS SELECT flag AS v FROM t UNION SELECT a FROM u",
		"CREATE VIEW u2 AS SELECT flag AS v FROM t UNION SELECT 1 FROM u",
		"CREATE VIEW u3 AS SELECT flag AS v FROM t UNION ALL SELECT ok FROM t",
		"CREATE VIEW u4 AS SELECT a AS v FROM u UNION SELECT flag FROM t",
		"CREATE VIEW u5 AS SELECT a AS v FROM t UNION SELECT a FROM u",
		"CREATE VIEW u6 AS SELECT flag AS v FROM t UNION SELECT flag FROM u",
		"CREATE VIEW u7 AS SELECT (id + 1) AS id, flag AS v FROM t UNION SELECT id, a FROM u",
		// MySQL keeps the parentheses of a branch that has a LIMIT.
		"CREATE VIEW p1 AS SELECT flag AS v FROM t UNION (SELECT a FROM u ORDER BY a LIMIT 1)",
		"CREATE VIEW p2 AS SELECT a AS v FROM u UNION (SELECT flag FROM t ORDER BY flag LIMIT 1)",
		"CREATE VIEW p3 AS (SELECT flag AS v FROM t ORDER BY flag LIMIT 1) UNION SELECT a FROM u",
		"CREATE VIEW p4 AS (SELECT flag AS v FROM t ORDER BY flag LIMIT 1) UNION ALL (SELECT ok FROM t ORDER BY ok LIMIT 1)",
		"CREATE VIEW k1 AS SELECT t.id FROM t JOIN u ON t.flag = u.flag",
		"CREATE VIEW k2 AS SELECT id FROM t WHERE flag = ok",
		"CREATE VIEW k3 AS SELECT id FROM t WHERE flag = a",
		"CREATE VIEW k4 AS SELECT t.id FROM t JOIN u ON t.id = u.id WHERE t.flag <> u.a",
		"CREATE VIEW k5 AS SELECT t.id FROM t JOIN u ON t.id = u.id WHERE u.a = t.flag",
		// PostgreSQL accepts these: the other side is a boolean expression.
		"CREATE VIEW e1 AS SELECT id FROM t WHERE flag = (a > 5)",
		"CREATE VIEW e2 AS SELECT id, CASE WHEN a > 15 THEN flag ELSE (a > 5) END AS v FROM t",
	)

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, name := range []string{"c1", "c2", "u1", "u2", "u4", "u6", "u7", "p1", "p2", "p3", "k1", "k3", "k4", "k5"} {
		if want := "view `" + name + "` is not output: the boolean column `flag`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	for _, name := range []string{"e1", "e2"} {
		if want := "view `" + name + "` is output, but PostgreSQL may refuse it: the boolean column `flag`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	// The views above must reach the converter with their parentheses.
	for name, want := range map[string]int{"p1": 1, "p2": 1, "p3": 1, "p4": 2} {
		create := fmt.Sprint(cells(t, adminQuery{e}, "SHOW CREATE VIEW `"+db+"`.`"+name+"`"))
		if got := strings.Count(create, "(select "); got != want {
			t.Errorf("view %s: %d branches in parentheses, want %d: %s", name, got, want, create)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"c3"`, `"c4"`, `"e1"`, `"e2"`, `"k2"`, `"p4"`, `"u3"`, `"u5"`}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	// A boolean is read as 0 or 1, as MySQL has it.
	for _, c := range []struct{ view, columns, order string }{
		{"c3", "id,v", "id"}, {"c4", "id,v", "id"}, {"e1", "id", "id"}, {"e2", "id,v", "id"}, {"k2", "id", "id"},
		{"p4", "v", "p4.v"}, {"u3", "v", "u3.v"}, {"u5", "v", "u5.v"},
	} {
		columns := strings.Split(c.columns, ",")
		text := slices.Clone(columns)
		for i := range text {
			text[i] += "::int::text"
		}
		want := cells(t, my, "SELECT "+c.columns+" FROM `"+db+"`.`"+c.view+"` ORDER BY "+c.order)
		got := pgCells(t, conn, db, "SELECT "+strings.Join(text, ", ")+" FROM "+c.view+" ORDER BY "+c.order)
		if !reflect.DeepEqual(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", c.view, want, got)
		}
	}

	// The evidence for the refusals: PostgreSQL itself refuses the views as they
	// would be converted. CockroachDB's answers are not what was decided on.
	if pg.cockroach {
		return
	}
	const (
		undefinedOperator = "42883"
		datatypeMismatch  = "42804"
	)
	// pgCells has set search_path to the database's schema.
	for _, c := range []struct{ name, body, code string }{
		{"c1", `select (case when ("t"."a" > 15) then "t"."flag" else 1 end) AS "v" from "t"`, datatypeMismatch},
		{"c2", `select (case when ("t"."a" > 15) then 1 else "t"."flag" end) AS "v" from "t"`, datatypeMismatch},
		{"u1", `select "t"."flag" AS "v" from "t" union select "u"."a" AS "a" from "u"`, datatypeMismatch},
		{"u2", `select "t"."flag" AS "v" from "t" union select 1 AS "1" from "u"`, datatypeMismatch},
		{"u4", `select "u"."a" AS "v" from "u" union select "t"."flag" AS "flag" from "t"`, datatypeMismatch},
		{"u6", `select "t"."flag" AS "v" from "t" union select "u"."flag" AS "flag" from "u"`, datatypeMismatch},
		{"u7", `select ("t"."id" + 1) AS "id","t"."flag" AS "v" from "t" union select "u"."id" AS "id","u"."a" AS "a" from "u"`, datatypeMismatch},
		{"p1", `select "t"."flag" AS "v" from "t" union (select "u"."a" AS "a" from "u" order by "u"."a" limit 1)`, datatypeMismatch},
		{"p3", `(select "t"."flag" AS "v" from "t" order by "t"."flag" limit 1) union select "u"."a" AS "a" from "u"`, datatypeMismatch},
		{"k1", `select "t"."id" AS "id" from ("t" join "u" on(("t"."flag" = "u"."flag")))`, undefinedOperator},
		{"k3", `select "t"."id" AS "id" from "t" where ("t"."flag" = "t"."a")`, undefinedOperator},
		{"k4", `select "t"."id" AS "id" from ("t" join "u" on(("t"."id" = "u"."id"))) where ("t"."flag" <> "u"."a")`, undefinedOperator},
		{"k5", `select "t"."id" AS "id" from ("t" join "u" on(("t"."id" = "u"."id"))) where ("u"."a" = "t"."flag")`, undefinedOperator},
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s in schema %s: err = %v, want SQLSTATE %s", c.name, pgx.Identifier{db}.Sanitize(), err, c.code)
		}
	}
}
