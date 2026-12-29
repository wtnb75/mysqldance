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
	boolAsNumber := e.isMariaDB(t) || e.isMySQLBefore57(t)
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
		// A view passes the boolean columns on, including a COALESCE result and
		// a relaxed IN predicate.
		"CREATE VIEW z AS SELECT id, flag AS active, COALESCE(flag,FALSE) AS x FROM t",
		"CREATE VIEW zin AS SELECT id, (flag IN (TRUE,FALSE)) AS x FROM t",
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
		// Refused: the result of the relaxed IN or BETWEEN predicate is used as a
		// number.
		"CREATE VIEW r_i_eq AS SELECT id FROM t WHERE (flag IN (TRUE,FALSE)) = 1",
		"CREATE VIEW r_i_add AS SELECT id, (flag IN (TRUE,FALSE)) + 1 AS v FROM t",
		"CREATE VIEW r_i_sum AS SELECT SUM((flag IN (TRUE,FALSE))) AS v FROM t",
		"CREATE VIEW r_i_case AS SELECT id, CASE WHEN a > 0 THEN (flag IN (TRUE,FALSE)) ELSE 1 END AS v FROM t",
		"CREATE VIEW r_i_union AS SELECT (flag IN (TRUE,FALSE)) AS v FROM t UNION SELECT 1 AS v",
		"CREATE VIEW r_b_eq AS SELECT id FROM t WHERE (flag BETWEEN FALSE AND TRUE) = 1",
		"CREATE VIEW r_b_add AS SELECT id, (flag BETWEEN FALSE AND TRUE) + 1 AS v FROM t",
		// Refused: the relaxed IN result is read through the view zin or a
		// derived table.
		"CREATE VIEW r_zin_eq AS SELECT id FROM zin WHERE x = 1",
		"CREATE VIEW r_zin_add AS SELECT id, x + 1 AS v FROM zin",
		"CREATE VIEW r_zin_sum AS SELECT SUM(x) AS v FROM zin",
		"CREATE VIEW r_der_add AS SELECT id, d.x + 1 AS v FROM (SELECT id, flag IN (TRUE,FALSE) AS x FROM t) d",
	)

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	refused := []string{"r_i_num", "r_i_col", "r_i_expr", "r_i_sub_expr", "r_i_sub_int", "r_i_sub_union",
		"r_b_num", "r_c_num", "r_n_num", "r_eq", "r_add", "r_sum", "r_case", "r_union", "r_nested",
		"r_view_eq", "r_view_add", "r_view_sum", "r_i_eq", "r_i_add", "r_i_sum", "r_i_case", "r_i_union",
		"r_b_eq", "r_b_add", "r_zin_eq", "r_zin_add", "r_zin_sum", "r_der_add"}
	if boolAsNumber {
		// MariaDB and MySQL 5.5 and 5.6 store TRUE and FALSE as 1 and 0, so the
		// views that use them in a relaxed form are refused there.
		refused = append(refused, "vi1", "vi2", "vb1", "vb2", "vc1", "vc2", "vc3", "z", "vz1", "vz2", "zin")
	}
	for _, name := range refused {
		if want := "view `" + name + "` is not output: "; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	for _, c := range []struct{ name, view string }{
		{"r_view_eq", "z"}, {"r_view_add", "z"}, {"r_view_sum", "z"},
		{"r_zin_eq", "zin"}, {"r_zin_add", "zin"}, {"r_zin_sum", "zin"},
	} {
		want := "view `" + c.name + "` is not output: "
		if boolAsNumber {
			want += "it reads the view `" + c.view + "`, which is not output"
		} else {
			want += "the boolean column `x` of the view `" + c.view + "`"
		}
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	type comparedView struct{ view, columns string }
	output := []string{`"vb1"`, `"vb2"`, `"vc1"`, `"vc2"`, `"vc3"`, `"vi1"`, `"vi2"`, `"vi3"`, `"vi4"`, `"vz1"`, `"vz2"`, `"z"`, `"zin"`}
	compared := []comparedView{
		{"vb1", "id,v"}, {"vb2", "id,v"}, {"vc1", "id,v"}, {"vc2", "id,v"}, {"vc3", "id,v"},
		{"vi1", "id,v"}, {"vi2", "id,v"}, {"vi3", "id,v"}, {"vi4", "id,v"},
		{"vz1", "id,v"}, {"vz2", "id,v"}, {"z", "id,active,x"}, {"zin", "id,x"},
	}
	if boolAsNumber {
		output = []string{`"vi3"`, `"vi4"`}
		compared = []comparedView{{"vi3", "id,v"}, {"vi4", "id,v"}}
	}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q\n%s", got, output, log)
	}
	for _, c := range compared {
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
	raw := []struct{ name, body, code string }{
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
		{"r_i_eq", `select "t"."id" AS "id" from "t" where (("t"."flag" in (true,false)) = 1)`, undefinedOperator},
		{"r_i_add", `select (("t"."flag" in (true,false)) + 1) AS "v" from "t"`, undefinedOperator},
		{"r_i_sum", `select sum(("t"."flag" in (true,false))) AS "v" from "t"`, undefinedOperator},
		{"r_i_case", `select (case when ("t"."a" > 0) then ("t"."flag" in (true,false)) else 1 end) AS "v" from "t"`, datatypeMismatch},
		{"r_i_union", `select ("t"."flag" in (true,false)) AS "v" from "t" union select 1 AS "1"`, datatypeMismatch},
		{"r_b_eq", `select "t"."id" AS "id" from "t" where (("t"."flag" between false and true) = 1)`, undefinedOperator},
		{"r_b_add", `select (("t"."flag" between false and true) + 1) AS "v" from "t"`, undefinedOperator},
		{"r_der_add", `select "d"."id" AS "id",("d"."x" + 1) AS "v" from (select "t"."id" AS "id",("t"."flag" in (true,false)) AS "x" from "t") "d"`, undefinedOperator},
	}
	if !boolAsNumber {
		raw = append(raw,
			struct{ name, body, code string }{"r_view_eq", `select "z"."id" AS "id" from "z" where ("z"."x" = 1)`, undefinedOperator},
			struct{ name, body, code string }{"r_view_add", `select ("z"."x" + 1) AS "v" from "z"`, undefinedOperator},
			struct{ name, body, code string }{"r_view_sum", `select sum("z"."x") AS "v" from "z"`, undefinedOperator},
			struct{ name, body, code string }{"r_zin_eq", `select "zin"."id" AS "id" from "zin" where ("zin"."x" = 1)`, undefinedOperator},
			struct{ name, body, code string }{"r_zin_add", `select ("zin"."x" + 1) AS "v" from "zin"`, undefinedOperator},
			struct{ name, body, code string }{"r_zin_sum", `select sum("zin"."x") AS "v" from "zin"`, undefinedOperator},
		)
	}
	for _, c := range raw {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s: err = %v, want SQLSTATE %s", c.name, err, c.code)
		}
	}
}
