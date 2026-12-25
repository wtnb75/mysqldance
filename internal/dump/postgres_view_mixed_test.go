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
	"mysqldance/internal/source"
)

// Views that mix a boolean column (TINYINT(1)) and an integer in a CASE, a
// UNION, a comparison, IN or BETWEEN are not output, and the others are restored
// by a real PostgreSQL (design section 21).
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
		"CREATE VIEW p4 AS (SELECT flag AS v FROM t ORDER BY flag LIMIT 1) UNION ALL (SELECT ok FROM t ORDER BY ok LIMIT 1)",
		"CREATE VIEW k1 AS SELECT t.id FROM t JOIN u ON t.flag = u.flag",
		"CREATE VIEW k2 AS SELECT id FROM t WHERE flag = ok",
		"CREATE VIEW k3 AS SELECT id FROM t WHERE flag = a",
		"CREATE VIEW k4 AS SELECT t.id FROM t JOIN u ON t.id = u.id WHERE t.flag <> u.a",
		"CREATE VIEW k5 AS SELECT t.id FROM t JOIN u ON t.id = u.id WHERE u.a = t.flag",
		// PostgreSQL accepts these: the other side is a boolean expression.
		"CREATE VIEW e1 AS SELECT id FROM t WHERE flag = (a > 5)",
		"CREATE VIEW e2 AS SELECT id, CASE WHEN a > 15 THEN flag ELSE (a > 5) END AS v FROM t",
		// The left side of a simple CASE, IN and BETWEEN is compared with each
		// WHEN value, element or bound.
		"CREATE VIEW s1 AS SELECT id, CASE flag WHEN 1 THEN 2 END AS v FROM t",
		"CREATE VIEW s2 AS SELECT id, CASE a WHEN 10 THEN 2 WHEN flag THEN 4 END AS v FROM t",
		"CREATE VIEW s3 AS SELECT id, CASE a WHEN flag THEN 1 END AS v FROM t",
		"CREATE VIEW i1 AS SELECT id, a IN (flag, 2) AS v FROM t",
		"CREATE VIEW i2 AS SELECT id, 1 IN (flag, 0) AS v FROM t",
		"CREATE VIEW i3 AS SELECT id, a NOT IN (flag, 2) AS v FROM t",
		"CREATE VIEW b1 AS SELECT id, a BETWEEN flag AND 2 AS v FROM t",
		"CREATE VIEW b2 AS SELECT id, a BETWEEN 0 AND flag AS v FROM t",
		"CREATE VIEW b3 AS SELECT id, 1 BETWEEN 0 AND flag AS v FROM t",
		"CREATE VIEW b4 AS SELECT id, a NOT BETWEEN 0 AND flag AS v FROM t",
		"CREATE VIEW o1 AS SELECT id, CASE flag WHEN TRUE THEN 1 ELSE 0 END AS v FROM t",
		"CREATE VIEW o2 AS SELECT id, CASE flag WHEN NULL THEN 1 ELSE 0 END AS v FROM t",
		"CREATE VIEW o4 AS SELECT id, TRUE IN (flag, FALSE) AS v FROM t",
		// PostgreSQL accepts these too: the other side is a boolean expression.
		"CREATE VIEW q1 AS SELECT id, CASE flag WHEN (a > 15) THEN 1 ELSE 0 END AS v FROM t",
		"CREATE VIEW q2 AS SELECT id, (a > 15) IN (flag, NULL) AS v FROM t",
		"CREATE VIEW q3 AS SELECT id, (a > 15) BETWEEN flag AND ok AS v FROM t",
	)
	// PostgreSQL compares flag and 1 with NULL one by one. CockroachDB wants one
	// type for the whole list and refuses the view: --target cockroachdb leaves it
	// out, while --target postgres against a CockroachDB server would fail to
	// restore it, so it is not made for that combination.
	cockroachTarget := pgTarget() == source.TargetCockroachDB
	if !pg.cockroach || cockroachTarget {
		e.exec(t, "CREATE VIEW o3 AS SELECT id, NULL IN (flag, 1) AS v FROM t")
	}
	if cockroachTarget {
		// Other mixed-type lists whose left side is not NULL are refused too.
		e.exec(t,
			"CREATE VIEW o5 AS SELECT id, TRUE IN (flag, 1) AS v FROM t",
			"CREATE VIEW o6 AS SELECT id, NULL IN (TRUE, 1) AS v FROM t",
		)
	}
	// MySQL 5.5 and 5.6 do not create a view whose first branch is in parentheses.
	firstInParens := !e.isMySQLBefore57(t)
	if firstInParens {
		e.exec(t, "CREATE VIEW p3 AS (SELECT flag AS v FROM t ORDER BY flag LIMIT 1) UNION SELECT a FROM u")
	}

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, name := range []string{"c1", "c2", "u1", "u2", "u4", "u6", "u7", "p1", "p2", "k1", "k3", "k4", "k5",
		"s1", "s2", "s3", "i1", "i2", "i3", "b1", "b2", "b3", "b4"} {
		if want := "view `" + name + "` is not output: the boolean column `flag`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	server := "PostgreSQL"
	if cockroachTarget {
		server = "CockroachDB"
	}
	for _, name := range []string{"e1", "e2", "q1", "q2", "q3"} {
		if want := "view `" + name + "` is output, but " + server + " may refuse it: the boolean column `flag`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	// The views above must reach the converter with their parentheses.
	parens := map[string]int{"p1": 1, "p2": 1, "p4": 2}
	if firstInParens {
		parens["p3"] = 1
		if want := "view `p3` is not output: the boolean column `flag`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	for name, want := range parens {
		create := fmt.Sprint(cells(t, adminQuery{e}, "SHOW CREATE VIEW `"+db+"`.`"+name+"`"))
		if got := strings.Count(create, "(select "); got != want {
			t.Errorf("view %s: %d branches in parentheses, want %d: %s", name, got, want, create)
		}
	}

	// MySQL can rewrite a predicate; these must reach the converter as written.
	for name, want := range map[string]string{
		"s1": "case ", "s2": "case ", "s3": "case ", "o1": "case ", "o2": "case ", "q1": "case ",
		"i1": " in (", "i2": " in (", "i3": " not in (", "o4": " in (", "q2": " in (",
		"b1": " between ", "b2": " between ", "b3": " between ", "b4": " not between ", "q3": " between ",
	} {
		create := fmt.Sprint(cells(t, adminQuery{e}, "SHOW CREATE VIEW `"+db+"`.`"+name+"`"))
		if !strings.Contains(create, want) {
			t.Errorf("view %s lacks %q: %s", name, want, create)
		}
	}

	if !pg.cockroach || cockroachTarget {
		create := fmt.Sprint(cells(t, adminQuery{e}, "SHOW CREATE VIEW `"+db+"`.o3"))
		if !strings.Contains(create, " in (") {
			t.Errorf("view o3 lacks %q: %s", " in (", create)
		}
	}
	if cockroachTarget {
		for _, name := range []string{"o3", "o5", "o6"} {
			if want := "view `" + name + "` is not output: the IN list mixes"; !strings.Contains(log, want) {
				t.Errorf("log lacks %q:\n%s", want, log)
			}
		}
	}

	// MariaDB and MySQL 5.5 and 5.6 store TRUE and FALSE as 1 and 0, so o1 and o4 compare a boolean
	// column with a number there, and PostgreSQL would refuse them.
	// MySQL 5.7 writes TRUE, 8.0 and later true.
	keepsTrue := strings.Contains(strings.ToLower(fmt.Sprint(cells(t, adminQuery{e}, "SHOW CREATE VIEW `"+db+"`.o1"))), " when true ")
	if !keepsTrue {
		for _, name := range []string{"o1", "o4"} {
			if want := "view `" + name + "` is not output: the boolean column `flag`"; !strings.Contains(log, want) {
				t.Errorf("log lacks %q:\n%s", want, log)
			}
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"c3"`, `"c4"`, `"e1"`, `"e2"`, `"k2"`, `"o1"`, `"o2"`, `"o4"`, `"p4"`,
		`"q1"`, `"q2"`, `"q3"`, `"u3"`, `"u5"`}
	compared := []struct{ view, columns, order string }{
		{"c3", "id,v", "id"}, {"c4", "id,v", "id"}, {"e1", "id", "id"}, {"e2", "id,v", "id"}, {"k2", "id", "id"},
		{"p4", "v", "p4.v"}, {"u3", "v", "u3.v"}, {"u5", "v", "u5.v"},
		{"o1", "id,v", "id"}, {"o2", "id,v", "id"}, {"o4", "id,v", "id"},
		{"q1", "id,v", "id"}, {"q2", "id,v", "id"}, {"q3", "id,v", "id"},
	}
	if !pg.cockroach && !cockroachTarget {
		output = slices.Insert(output, slices.Index(output, `"o4"`), `"o3"`)
		compared = append(compared, struct{ view, columns, order string }{"o3", "id,v", "id"})
	}
	if !keepsTrue {
		refused := func(view string) bool { return view == "o1" || view == "o4" }
		output = slices.DeleteFunc(output, func(name string) bool { return refused(strings.Trim(name, `"`)) })
		compared = slices.DeleteFunc(compared, func(c struct{ view, columns, order string }) bool { return refused(c.view) })
	}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	// A boolean is read as 0 or 1, as MySQL has it.
	for _, c := range compared {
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
		{"s1", `select (case "t"."flag" when 1 then 2 end) AS "v" from "t"`, undefinedOperator},
		{"s2", `select (case "t"."a" when 10 then 2 when "t"."flag" then 4 end) AS "v" from "t"`, undefinedOperator},
		{"s3", `select (case "t"."a" when "t"."flag" then 1 end) AS "v" from "t"`, undefinedOperator},
		{"i1", `select ("t"."a" in ("t"."flag",2)) AS "v" from "t"`, undefinedOperator},
		{"i2", `select (1 in ("t"."flag",0)) AS "v" from "t"`, undefinedOperator},
		{"i3", `select ("t"."a" not in ("t"."flag",2)) AS "v" from "t"`, undefinedOperator},
		{"b1", `select ("t"."a" between "t"."flag" and 2) AS "v" from "t"`, undefinedOperator},
		{"b2", `select ("t"."a" between 0 and "t"."flag") AS "v" from "t"`, undefinedOperator},
		{"b3", `select (1 between 0 and "t"."flag") AS "v" from "t"`, undefinedOperator},
		{"b4", `select ("t"."a" not between 0 and "t"."flag") AS "v" from "t"`, undefinedOperator},
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s in schema %s: err = %v, want SQLSTATE %s", c.name, pgx.Identifier{db}.Sanitize(), err, c.code)
		}
	}
}
