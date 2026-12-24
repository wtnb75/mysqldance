package dump

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mysqldance/internal/datafile"
)

// The ORDER BY of a grouped view and the aliases of HAVING: what is output is
// restored by a real PostgreSQL with the rows of MySQL, and what it refuses is
// not output (design section 21).
func TestPostgresViewOrderByAndHaving(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// Without ONLY_FULL_GROUP_BY, so that MySQL creates the refused views too.
	e.exec(t,
		"SET SESSION sql_mode = ''",
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, b INT NOT NULL)",
		"INSERT INTO t VALUES (1, 10, 5), (2, 10, 5), (3, 20, 7)",
		"CREATE VIEW h2 AS SELECT a, COUNT(*) AS n FROM t GROUP BY a HAVING a > 1",
		"CREATE VIEW h3 AS SELECT id, b FROM t GROUP BY id HAVING b > 1",
		"CREATE VIEW h4 AS SELECT a, COUNT(*) AS n FROM t GROUP BY a HAVING COUNT(*) > 1",
		"CREATE VIEW o2 AS SELECT a, COUNT(*) AS n FROM t GROUP BY a ORDER BY a DESC",
		"CREATE VIEW o3 AS SELECT id FROM t GROUP BY id ORDER BY b DESC",
		"CREATE VIEW o3_alias AS SELECT x.id FROM t x GROUP BY x.id ORDER BY x.b",
		"CREATE VIEW o4 AS SELECT a, COUNT(*) AS n FROM t GROUP BY a ORDER BY SUM(b) DESC",
		"CREATE VIEW o5 AS SELECT a, COUNT(*) AS n FROM t GROUP BY a ORDER BY n DESC",
		"CREATE VIEW o_expr AS SELECT a, COUNT(*) AS n FROM t GROUP BY a ORDER BY a + 1",
		"CREATE VIEW r_order AS SELECT a, COUNT(*) AS n FROM t GROUP BY a ORDER BY b DESC",
		"CREATE VIEW r_order_expr AS SELECT a, COUNT(*) AS n FROM t GROUP BY a ORDER BY b + 1",
		"CREATE VIEW r_having AS SELECT a, COUNT(*) AS n FROM t GROUP BY a HAVING n > 1",
		"CREATE VIEW r_having_as AS SELECT a AS z FROM t GROUP BY a HAVING z > 1",
		"CREATE VIEW r_having_all AS SELECT COUNT(*) AS n FROM t HAVING n > 0",
		"CREATE VIEW u_all AS SELECT id, a FROM t WHERE id < 2 GROUP BY id UNION ALL SELECT x.id, x.b FROM t x WHERE x.id > 1 GROUP BY x.id",
		"CREATE VIEW u_paren AS SELECT id FROM t WHERE id < 2 GROUP BY id UNION ALL (SELECT id FROM t WHERE id > 1 GROUP BY id ORDER BY id LIMIT 1)",
		"CREATE VIEW r_union_all AS SELECT a FROM t GROUP BY a UNION ALL SELECT b FROM t GROUP BY a",
		"CREATE VIEW r_union_paren AS SELECT a FROM t UNION ALL (SELECT b FROM t GROUP BY a LIMIT 1)",
		"CREATE VIEW h_cnt AS SELECT COUNT(*) AS n FROM t HAVING COUNT(*) > 0",
		"CREATE VIEW o_alias AS SELECT id, a AS z FROM t ORDER BY z DESC",
		"CREATE VIEW o_agg AS SELECT COUNT(*) AS n FROM t ORDER BY SUM(b)",
		"CREATE VIEW r_having_col AS SELECT a FROM t HAVING a > 1",
		"CREATE VIEW r_agg_order AS SELECT COUNT(0) AS n FROM t ORDER BY b",
		"CREATE VIEW r_alias_expr AS SELECT id, a * 2 AS z FROM t ORDER BY z + 1",
	)
	// MySQL 5.7 and later drop the ORDER BY of an aggregate query without GROUP
	// BY; MariaDB and MySQL 5.6 keep it, and only then the view is refused.
	var name, create, charset, collation string
	if err := e.admin.QueryRowContext(context.Background(), "SHOW CREATE VIEW `"+db+"`.`r_agg_order`").
		Scan(&name, &create, &charset, &collation); err != nil {
		t.Fatal(err)
	}
	keepsOrder := strings.Contains(strings.ToLower(create), "order by")
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	refused := map[string]string{
		"r_having_col":  "it reads `t`.`a` in HAVING without GROUP BY",
		"r_alias_expr":  "it reads `z` in an ORDER BY expression",
		"r_order":       "it orders by `t`.`b` without grouping it",
		"r_order_expr":  "it orders by `t`.`b` without grouping it",
		"r_having":      "it reads `n` in HAVING",
		"r_having_as":   "it reads `z` in HAVING",
		"r_having_all":  "it reads `n` in HAVING",
		"r_union_all":   "it selects `t`.`b` without grouping it",
		"r_union_paren": "it selects `t`.`b` without grouping it",
	}
	if keepsOrder {
		refused["r_agg_order"] = "it orders by `t`.`b` in an aggregate query without GROUP BY"
	}
	for view, what := range refused {
		if want := "view `" + view + "` is not output: " + what; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"h2"`, `"h3"`, `"h4"`, `"h_cnt"`, `"o2"`, `"o3"`, `"o3_alias"`, `"o4"`, `"o5"`, `"o_agg"`, `"o_alias"`, `"o_expr"`}
	if !keepsOrder {
		output = append(output, `"r_agg_order"`)
	}
	output = append(output, `"u_all"`, `"u_paren"`)
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	// The first column is the key of the view.
	columns := map[string]string{"h2": "a,n", "h3": "id,b", "h4": "a,n", "o2": "a,n", "o3": "id", "o3_alias": "id",
		"o4": "a,n", "o5": "a,n", "o_expr": "a,n",
		"u_all": "id,a", "u_paren": "id",
		"h_cnt": "n", "o_agg": "n", "o_alias": "id,z", "r_agg_order": "n"}
	for _, v := range output {
		v = strings.Trim(v, `"`)
		names := strings.Split(columns[v], ",")
		text := slices.Clone(names)
		for i := range text {
			text[i] += "::text"
		}
		want := cells(t, my, "SELECT "+columns[v]+" FROM `"+db+"`.`"+v+"` ORDER BY "+names[0])
		got := pgCells(t, conn, db, "SELECT "+strings.Join(text, ", ")+" FROM "+v+" ORDER BY "+names[0])
		if !reflect.DeepEqual(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", v, want, got)
		}
	}

	// The evidence for the refusals: PostgreSQL itself refuses the views as they
	// would be converted. CockroachDB's answers are not what was decided on.
	if pg.cockroach {
		return
	}
	const sel = `select "t"."a" AS "a",count(0) AS "n" from "t" group by "t"."a" `
	// pgCells has set search_path to the database's schema.
	for _, c := range []struct{ name, body, code string }{
		{"r_order", sel + `order by "t"."b" desc`, "42803"},       // grouping_error
		{"r_order_expr", sel + `order by ("t"."b" + 1)`, "42803"}, // grouping_error
		{"r_having", sel + `having ("n" > 1)`, "42703"},           // undefined_column
		{"r_having_as", `select "t"."a" AS "z" from "t" group by "t"."a" having ("z" > 1)`, "42703"},
		{"r_having_all", `select count(0) AS "n" from "t" having ("n" > 0)`, "42703"},
		{"r_having_col", `select "t"."a" AS "a" from "t" having ("t"."a" > 1)`, "42803"},
		{"r_agg_order", `select count(0) AS "n" from "t" order by "t"."b"`, "42803"},
		{"r_alias_expr", `select "t"."id" AS "id",("t"."a" * 2) AS "z" from "t" order by ("z" + 1)`, "42703"},
		{"r_union_all", `select "t"."a" AS "a" from "t" group by "t"."a" union all select "t"."b" AS "b" from "t" group by "t"."a"`, "42803"},
		{"r_union_paren", `select "t"."a" AS "a" from "t" union all (select "t"."b" AS "b" from "t" group by "t"."a" limit 1)`, "42803"},
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s: err = %v, want SQLSTATE %s", c.name, err, c.code)
		}
	}
}

// An expression of grouped columns in the SELECT list (design section 21.3:
// e1, e2, e4, e6 and e8) is output and gives the rows of MySQL.
func TestPostgresViewGroupedExpression(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// Without ONLY_FULL_GROUP_BY, so that MySQL creates the refused views too.
	e.exec(t,
		"SET SESSION sql_mode = ''",
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, b INT NOT NULL, name VARCHAR(10) NOT NULL)",
		"CREATE TABLE u (id INT NOT NULL PRIMARY KEY, a INT NOT NULL)",
		"INSERT INTO t VALUES (1, 10, 5, 'ab'), (2, 10, 5, 'ab'), (3, 20, 7, 'cd')",
		"INSERT INTO u VALUES (1, 10), (2, 30)",
		"CREATE VIEW e1 AS SELECT UPPER(name) AS x, COUNT(*) AS n FROM t GROUP BY name",
		"CREATE VIEW e2 AS SELECT a + 1 AS x FROM t GROUP BY a",
		"CREATE VIEW e4 AS SELECT COALESCE(a, 0) AS x FROM t GROUP BY a",
		"CREATE VIEW e6 AS SELECT a, CASE WHEN a > 15 THEN 1 ELSE 0 END AS x FROM t GROUP BY a",
		"CREATE VIEW e8 AS SELECT a AS x FROM t GROUP BY a UNION SELECT a + 1 FROM u GROUP BY a",
		"CREATE VIEW e_two AS SELECT a + b AS x FROM t GROUP BY a, b",
		"CREATE VIEW e_mixed AS SELECT a + 1 AS x FROM t GROUP BY a, UPPER(name)",
		"CREATE VIEW e_pk AS SELECT id, a + b AS x FROM t GROUP BY id",
		"CREATE VIEW e_pk_alias AS SELECT y.id, y.a + 1 AS x FROM t y GROUP BY y.id",
		"CREATE VIEW r_column AS SELECT b + 1 AS x FROM t GROUP BY a",
		"CREATE VIEW r_under AS SELECT LOWER(name) AS x FROM t GROUP BY UPPER(name)",
		"CREATE VIEW r_other_pk AS SELECT t.a + u.a AS x FROM t JOIN u ON t.id = u.id GROUP BY t.id",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for view, column := range map[string]string{
		"r_column":   "`t`.`b`",
		"r_under":    "`t`.`name`",
		"r_other_pk": "`u`.`a`",
	} {
		if want := "view `" + view + "` is not output: it selects " + column + " without grouping it"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	// The first column is the key of the view.
	columns := map[string]string{"e1": "x,n", "e2": "x", "e4": "x", "e6": "a,x", "e8": "x",
		"e_mixed": "x", "e_pk": "id,x", "e_pk_alias": "id,x", "e_two": "x"}
	views := slices.Sorted(maps.Keys(columns))
	output := make([]string, len(views))
	for i, v := range views {
		output[i] = `"` + v + `"`
	}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	for _, v := range views {
		names := strings.Split(columns[v], ",")
		text := slices.Clone(names)
		for i := range text {
			text[i] += "::text"
		}
		want := cells(t, my, "SELECT "+columns[v]+" FROM `"+db+"`.`"+v+"` ORDER BY "+names[0])
		got := pgCells(t, conn, db, "SELECT "+strings.Join(text, ", ")+" FROM "+v+" ORDER BY "+names[0])
		if !reflect.DeepEqual(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", v, want, got)
		}
	}

	// PostgreSQL itself refuses what is not output (grouping_error).
	if pg.cockroach {
		return
	}
	for name, body := range map[string]string{
		"r_column":   `select ("t"."b" + 1) AS "x" from "t" group by "t"."a"`,
		"r_under":    `select lower("t"."name") AS "x" from "t" group by upper("t"."name")`,
		"r_other_pk": `select ("t"."a" + "u"."a") AS "x" from ("t" join "u" on(("t"."id" = "u"."id"))) group by "t"."id"`,
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+name+" AS "+body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42803" {
			t.Errorf("raw view %s: err = %v, want SQLSTATE 42803", name, err)
		}
	}
}
