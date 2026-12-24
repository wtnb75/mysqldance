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

// A column that is not boolean, read through another view, is judged like the
// column of the table (design section 21.6): a view that mixes it with a boolean
// or uses it as a condition is not output, and the others are restored by a real
// PostgreSQL.
func TestPostgresViewThroughViewNotBoolean(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT NOT NULL PRIMARY KEY, a INT NOT NULL, price DECIMAL(10,2) NOT NULL, "+
			"ratio DOUBLE NOT NULL, label VARCHAR(20) NOT NULL, flag TINYINT(1) NOT NULL)",
		"CREATE TABLE u (id INT NOT NULL PRIMARY KEY, flag INT NOT NULL)",
		"INSERT INTO t VALUES (1, 1, 1.50, 0.5, 'x', 1), (2, 20, 2.00, 2, 'y', 0)",
		"INSERT INTO u VALUES (1, 1), (2, 7)",
		// z_base passes columns through; u.flag is an integer named like the
		// boolean t.flag. The readers sort before the views they read.
		"CREATE VIEW z_base AS SELECT t.id, t.a, t.price, t.ratio, t.label, t.flag AS active, u.flag "+
			"FROM t JOIN u ON t.id = u.id",
		"CREATE VIEW z_bool AS SELECT flag AS c FROM t UNION ALL SELECT NULL",
		"CREATE VIEW z_int AS SELECT a AS c FROM t UNION ALL SELECT flag FROM u",

		"CREATE VIEW r_a AS SELECT id FROM z_base WHERE a = active",
		"CREATE VIEW r_price AS SELECT id FROM z_base WHERE price = active",
		"CREATE VIEW r_ratio AS SELECT id FROM z_base WHERE ratio = active",
		"CREATE VIEW r_label AS SELECT id FROM z_base WHERE label = active",
		"CREATE VIEW r_case AS SELECT CASE WHEN id > 1 THEN a ELSE active END AS v FROM z_base",
		"CREATE VIEW r_if AS SELECT IF(a, 1, 0) AS v FROM z_base",
		"CREATE VIEW r_bool AS SELECT c + 1 AS v FROM z_bool",
		"CREATE VIEW r_int AS SELECT z_base.id FROM z_int JOIN z_base ON z_int.c = z_base.active",

		"CREATE VIEW o_columns AS SELECT id FROM z_base WHERE a = id",
		"CREATE VIEW o_number AS SELECT a + 1 AS v FROM z_base WHERE a = 1",
		"CREATE VIEW o_shared_column AS SELECT id FROM z_base WHERE flag = a",
		"CREATE VIEW o_shared_number AS SELECT id FROM z_base WHERE flag = 1",
		"CREATE VIEW o_shared_sum AS SELECT flag + 1 AS v FROM z_base",
		"CREATE VIEW o_shared_in AS SELECT id FROM z_base WHERE flag IN (1, 2)",
	)

	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, name := range []string{"r_a", "r_price", "r_ratio", "r_label", "r_case", "r_if", "r_bool", "r_int"} {
		if want := "view `" + name + "` is not output: "; !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	output := []string{`"o_columns"`, `"o_number"`, `"o_shared_column"`, `"o_shared_in"`, `"o_shared_number"`,
		`"o_shared_sum"`, `"z_base"`, `"z_bool"`, `"z_int"`}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got, output) {
		t.Errorf("views = %q, want %q", got, output)
	}
	for view, column := range map[string]string{
		"o_columns": "id", "o_number": "v", "o_shared_column": "id", "o_shared_in": "id", "o_shared_number": "id",
		"o_shared_sum": "v",
	} {
		want := cells(t, my, "SELECT "+column+" FROM `"+db+"`.`"+view+"` ORDER BY 1")
		got := pgCells(t, conn, db, "SELECT "+column+"::text FROM "+view+" ORDER BY "+view+"."+column)
		if !slices.Equal(got, want) || len(got) == 0 {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", view, want, got)
		}
	}

	// The evidence for the refusals: PostgreSQL itself refuses the views as they
	// would be converted, on the views they read. CockroachDB's answers are not
	// what was decided on.
	if pg.cockroach {
		return
	}
	const (
		undefinedOperator = "42883"
		datatypeMismatch  = "42804"
	)
	// pgCells has set search_path to the database's schema.
	for _, c := range []struct{ name, body, code string }{
		{"r_a", `select "id" from "z_base" where ("a" = "active")`, undefinedOperator},
		{"r_price", `select "id" from "z_base" where ("price" = "active")`, undefinedOperator},
		{"r_ratio", `select "id" from "z_base" where ("ratio" = "active")`, undefinedOperator},
		{"r_label", `select "id" from "z_base" where ("label" = "active")`, undefinedOperator},
		{"r_case", `select (case when ("id" > 1) then "a" else "active" end) AS "v" from "z_base"`, datatypeMismatch},
		{"r_if", `select (case when "a" then 1 else 0 end) AS "v" from "z_base"`, datatypeMismatch},
		{"r_bool", `select ("c" + 1) AS "v" from "z_bool"`, undefinedOperator},
		{"r_int", `select "z_base"."id" from "z_int" join "z_base" on (("z_int"."c" = "z_base"."active"))`, undefinedOperator},
	} {
		_, err := conn.Exec(context.Background(), "CREATE VIEW raw_"+c.name+" AS "+c.body)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Errorf("raw view %s: err = %v, want SQLSTATE %s", c.name, err, c.code)
		}
	}
}
