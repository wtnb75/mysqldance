package dump

import (
	"context"
	"errors"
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
