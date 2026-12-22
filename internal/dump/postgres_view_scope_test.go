package dump

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mysqldance/internal/datafile"
)

// A boolean or generated column is judged by the table it belongs to, not by
// its name: the views of the integer columns of u are restored by a real
// PostgreSQL, and those it refuses are not output (design section 21).
func TestPostgresViewColumnScope(t *testing.T) {
	e := newEnv(t)
	// t.gen is generated where the server has generated columns (not MySQL 5.5
	// and 5.6); there u.gen has no namesake and n4 is left out.
	hasGen := !e.isMySQLBefore57(t)
	// MariaDB, MySQL 5.5 and 5.6 store "flag IN (TRUE, FALSE)" as "in (1,0)",
	// which is valid on an integer column, so v_bool is output there.
	boolAsNumber := e.isMariaDB(t) || e.isMySQLBefore57(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	gen := "gen INT NULL"
	if hasGen {
		gen = "gen INT AS (a + 1) VIRTUAL"
	}
	e.exec(t,
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, flag TINYINT(1) NOT NULL, "+gen+")",
		"INSERT INTO t (id, a, flag) VALUES (1, 10, 1), (2, 20, 0)",
		"CREATE TABLE u (id INT NOT NULL PRIMARY KEY, flag INT NOT NULL, gen INT NOT NULL)",
		"INSERT INTO u VALUES (1, 1, 100), (2, 5, 200)",
		"CREATE VIEW n1 AS SELECT id, flag + 1 AS v FROM u",
		"CREATE VIEW n2 AS SELECT id FROM u WHERE flag = 1",
		"CREATE VIEW n3 AS SELECT id, gen FROM u",
		"CREATE VIEW n5 AS SELECT x.id, x.flag + 1 AS v FROM u x",
		"CREATE VIEW n6 AS SELECT SUM(flag) AS v FROM u",
		"CREATE VIEW n7 AS SELECT id, flag + 1 AS v FROM t",
		"CREATE VIEW v_flag AS SELECT id, flag FROM t",
		"CREATE VIEW v_flag_eq AS SELECT id FROM v_flag WHERE flag = 1",
		// u.flag is an integer, but what it is compared with is a boolean.
		"CREATE VIEW v_in AS SELECT id FROM u WHERE flag IN (SELECT flag FROM t)",
		"CREATE VIEW v_sum AS SELECT flag + (SELECT flag FROM t LIMIT 1) AS v FROM u",
		"CREATE VIEW v_bool AS SELECT id FROM u WHERE flag IN (TRUE, FALSE)",
	)
	refused := []string{"view `n7` is not output: the boolean column `flag`", "view `v_flag_eq` is not output: the boolean column `flag`",
		"view `v_in` is not output: the column `flag` is compared by IN or BETWEEN",
		"view `v_sum` is not output: the column `flag` is used in arithmetic"}
	output := []string{`"n1"`, `"n2"`, `"n3"`, `"n5"`, `"n6"`}
	compared := []struct{ view, columns, order string }{
		{"n1", "id,v", "id"}, {"n2", "id", "id"}, {"n3", "id,gen", "id"}, {"n5", "id,v", "id"}, {"n6", "v", "v"},
	}
	if boolAsNumber {
		output = append(output, `"v_bool"`)
		compared = append(compared, struct{ view, columns, order string }{"v_bool", "id", "id"})
	} else {
		refused = append(refused, "view `v_bool` is not output: the column `flag` is compared by IN or BETWEEN")
	}
	output = append(output, `"v_flag"`)
	if hasGen {
		e.exec(t, "CREATE VIEW n4 AS SELECT id, gen FROM t")
		refused = append(refused, "view `n4` is not output: it reads the column `gen`, which is a generated column")
	}
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, want := range refused {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	for _, c := range compared {
		columns := strings.Split(c.columns, ",")
		text := slices.Clone(columns)
		for i := range text {
			text[i] += "::text"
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
	// v_flag is there, so a refusal is not for a missing relation.
	raw := []struct{ name, create, code string }{
		{"n7", `CREATE VIEW raw_n7 AS select "t"."id" AS "id",("t"."flag" + 1) AS "v" from "t"`, "42883"}, // undefined_function (operator)
		{"v_flag_eq", `CREATE VIEW raw_eq AS select "v_flag"."id" AS "id" from "v_flag" where ("v_flag"."flag" = 1)`, "42883"},
	}
	raw = append(raw, struct{ name, create, code string }{
		"v_in", `CREATE VIEW raw_in AS select "u"."id" AS "id" from "u" where "u"."flag" in (select "t"."flag" from "t")`, "42883"},
		struct{ name, create, code string }{
			"v_sum", `CREATE VIEW raw_sum AS select ("u"."flag" + (select "t"."flag" from "t" limit 1)) AS "v" from "u"`, "42883"},
		struct{ name, create, code string }{
			"v_bool", `CREATE VIEW raw_bool AS select "u"."id" AS "id" from "u" where ("u"."flag" in (true,false))`, "42883"})
	if hasGen {
		raw = append(raw, struct{ name, create, code string }{
			"n4", `CREATE VIEW raw_n4 AS select "t"."id" AS "id","t"."gen" AS "gen" from "t"`, "42703"}) // undefined_column
	}
	// pgCells has set search_path to the database's schema.
	for _, c := range raw {
		_, err := conn.Exec(context.Background(), c.create)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s in schema %s: err = %v, want SQLSTATE %s", c.name, pgx.Identifier{db}.Sanitize(), err, c.code)
		}
	}
}
