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

// A boolean column (TINYINT(1)) is output in IN, BETWEEN, COALESCE, IFNULL and
// NULLIF when every other operand is boolean, and is refused when the result is
// used as a number or an operand has another type (B-289).
func TestPostgresViewBooleanOperands(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, flag TINYINT(1) NOT NULL, ok TINYINT(1) NOT NULL)",
		"INSERT INTO t VALUES (1, 10, 1, 1), (2, 20, 0, 1), (3, 30, 0, 0)",
		"CREATE VIEW vi1 AS SELECT id, flag IN (TRUE,FALSE) AS v FROM t",
		"CREATE VIEW vi2 AS SELECT id, flag NOT IN (FALSE,NULL) AS v FROM t",
		"CREATE VIEW vi3 AS SELECT id, flag IN (SELECT ok FROM t) AS v FROM t",
		"CREATE VIEW vi4 AS SELECT id, flag NOT IN (SELECT ok FROM t) AS v FROM t",
		"CREATE VIEW vb1 AS SELECT id, flag BETWEEN FALSE AND TRUE AS v FROM t",
		"CREATE VIEW vb2 AS SELECT id, flag NOT BETWEEN FALSE AND TRUE AS v FROM t",
		"CREATE VIEW vc1 AS SELECT id, COALESCE(flag,FALSE) AS v FROM t",
		"CREATE VIEW vc2 AS SELECT id, IFNULL(flag,TRUE) AS v FROM t",
		"CREATE VIEW vc3 AS SELECT id, NULLIF(flag,FALSE) AS v FROM t",
		// A view passes the boolean columns on, including a COALESCE result.
		"CREATE VIEW z AS SELECT id, flag AS active, COALESCE(flag,FALSE) AS x FROM t",
		"CREATE VIEW vz1 AS SELECT id, active IN (TRUE,FALSE) AS v FROM z",
		"CREATE VIEW vz2 AS SELECT id, COALESCE(x,FALSE) AS v FROM z",
		// Refused: a number, a non-boolean column, an expression or an invalid subquery.
		"CREATE VIEW r_i_num AS SELECT id, flag IN (TRUE,1) AS v FROM t",
		"CREATE VIEW r_i_col AS SELECT id, flag IN (TRUE,a) AS v FROM t",
		"CREATE VIEW r_i_expr AS SELECT id, flag IN (TRUE,abs(a)) AS v FROM t",
		"CREATE VIEW r_i_sub_expr AS SELECT id, flag IN (SELECT abs(a) FROM t) AS v FROM t",
		"CREATE VIEW r_i_sub_int AS SELECT id, flag IN (SELECT a FROM t) AS v FROM t",
		"CREATE VIEW r_i_sub_union AS SELECT id, flag IN (SELECT flag FROM t UNION SELECT a FROM t) AS v FROM t",
		"CREATE VIEW r_b_num AS SELECT id, flag BETWEEN FALSE AND 1 AS v FROM t",
		"CREATE VIEW r_c_num AS SELECT id, COALESCE(flag,1) AS v FROM t",
		"CREATE VIEW r_n_num AS SELECT id, NULLIF(flag,0) AS v FROM t",
		// Refused: the result of the relaxed call is used as a number.
		"CREATE VIEW r_eq AS SELECT id FROM t WHERE COALESCE(flag,FALSE) = 1",
		"CREATE VIEW r_add AS SELECT id, IFNULL(flag,FALSE) + 1 AS v FROM t",
		"CREATE VIEW r_sum AS SELECT SUM(COALESCE(flag,FALSE)) AS v FROM t",
		"CREATE VIEW r_case AS SELECT id, CASE WHEN a > 0 THEN COALESCE(flag,FALSE) ELSE 1 END AS v FROM t",
		"CREATE VIEW r_union AS SELECT COALESCE(flag,FALSE) AS v FROM t UNION SELECT 1 AS v",
		"CREATE VIEW r_nested AS SELECT id FROM t WHERE COALESCE(COALESCE(flag,FALSE),FALSE) = 1",
		// Refused: the relaxed COALESCE result is read through the view z.
		"CREATE VIEW r_view_eq AS SELECT id FROM z WHERE x = 1",
		"CREATE VIEW r_view_add AS SELECT id, x + 1 AS v FROM z",
		"CREATE VIEW r_view_sum AS SELECT SUM(x) AS v FROM z",
	)

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, name := range []string{"r_i_num", "r_i_col", "r_i_expr", "r_i_sub_expr", "r_i_sub_int", "r_i_sub_union",
		"r_b_num", "r_c_num", "r_n_num", "r_eq", "r_add", "r_sum", "r_case", "r_union", "r_nested",
		"r_view_eq", "r_view_add", "r_view_sum"} {
		if want := "view `" + name + "` is not output: "; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	for _, name := range []string{"r_view_eq", "r_view_add", "r_view_sum"} {
		if want := "view `" + name + "` is not output: the boolean column `x` of the view `z`"; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"vb1"`, `"vb2"`, `"vc1"`, `"vc2"`, `"vc3"`, `"vi1"`, `"vi2"`, `"vi3"`, `"vi4"`, `"vz1"`, `"vz2"`, `"z"`}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q\n%s", got, output, log)
	}
	for _, c := range []struct{ view, columns string }{
		{"vb1", "id,v"}, {"vb2", "id,v"}, {"vc1", "id,v"}, {"vc2", "id,v"}, {"vc3", "id,v"},
		{"vi1", "id,v"}, {"vi2", "id,v"}, {"vi3", "id,v"}, {"vi4", "id,v"},
		{"vz1", "id,v"}, {"vz2", "id,v"}, {"z", "id,active,x"},
	} {
		cols := strings.Split(c.columns, ",")
		text := slices.Clone(cols)
		for i := range text {
			text[i] += "::int::text"
		}
		want := cells(t, my, "SELECT "+c.columns+" FROM `"+db+"`.`"+c.view+"` ORDER BY id")
		got := pgCells(t, conn, db, "SELECT "+strings.Join(text, ", ")+" FROM "+c.view+" ORDER BY id")
		if !reflect.DeepEqual(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", c.view, want, got)
		}
	}

	// The evidence for the refusals: PostgreSQL itself refuses the view as it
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
		{"r_i_num", `select ("t"."flag" in (true,1)) AS "v" from "t"`, undefinedOperator},
		{"r_i_col", `select ("t"."flag" in (true,"t"."a")) AS "v" from "t"`, undefinedOperator},
		{"r_i_expr", `select ("t"."flag" in (true,abs("t"."a"))) AS "v" from "t"`, undefinedOperator},
		{"r_i_sub_expr", `select ("t"."flag" in (select abs("t"."a") from "t")) AS "v" from "t"`, undefinedOperator},
		{"r_i_sub_int", `select ("t"."flag" in (select "t"."a" from "t")) AS "v" from "t"`, undefinedOperator},
		{"r_i_sub_union", `select ("t"."flag" in (select "t"."flag" from "t" union select "t"."a" from "t")) AS "v" from "t"`, datatypeMismatch},
		{"r_b_num", `select ("t"."flag" between false and 1) AS "v" from "t"`, undefinedOperator},
		{"r_c_num", `select coalesce("t"."flag",1) AS "v" from "t"`, datatypeMismatch},
		{"r_n_num", `select nullif("t"."flag",0) AS "v" from "t"`, undefinedOperator},
		{"r_eq", `select "t"."id" AS "id" from "t" where (coalesce("t"."flag",false) = 1)`, undefinedOperator},
		{"r_add", `select (coalesce("t"."flag",false) + 1) AS "v" from "t"`, undefinedOperator},
		{"r_sum", `select sum(coalesce("t"."flag",false)) AS "v" from "t"`, undefinedOperator},
		{"r_case", `select (case when ("t"."a" > 0) then coalesce("t"."flag",false) else 1 end) AS "v" from "t"`, datatypeMismatch},
		{"r_union", `select coalesce("t"."flag",false) AS "v" from "t" union select 1 AS "1"`, datatypeMismatch},
		{"r_nested", `select "t"."id" AS "id" from "t" where (coalesce(coalesce("t"."flag",false),false) = 1)`, undefinedOperator},
		{"r_view_eq", `select "z"."id" AS "id" from "z" where ("z"."x" = 1)`, undefinedOperator},
		{"r_view_add", `select ("z"."x" + 1) AS "v" from "z"`, undefinedOperator},
		{"r_view_sum", `select sum("z"."x") AS "v" from "z"`, undefinedOperator},
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s: err = %v, want SQLSTATE %s", c.name, err, c.code)
		}
	}
}
