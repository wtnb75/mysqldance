package source

import (
	"context"
	"strings"
	"testing"
)

// B-221: a unique index that reads a column through a generated column or an
// expression makes a rule that breaks keys an error, on what the server itself
// writes for the expression. The literals before the column names hold a quote
// and a backslash, which some servers escape once more. Generated columns are
// missing on MySQL 5.6 and 5.5, expression key parts on every MySQL 5 and on
// MariaDB; reading the catalog works there all the same.
func TestMaskCatalogReadsUniqueExpressions(t *testing.T) {
	cfg, db, conn := testDB(t)
	generated := !isMySQLBefore57(t, conn)
	functional := !isMySQL5(t, conn) && !isMariaDB(t, conn)
	// TiDB allows few functions in an expression key part by default.
	tidb := isTiDB(t, conn)

	mustExec(t, conn, "CREATE TABLE plain_uq (id INT PRIMARY KEY, code VARCHAR(20), UNIQUE KEY uq_code (code))")
	if generated {
		mustExec(t, conn,
			`CREATE TABLE gen_uq (id INT PRIMARY KEY, one VARCHAR(20), two VARCHAR(20), free VARCHAR(20), doc JSON NULL,
			g_one VARCHAR(40) AS (concat('it''s \\ ', one)) STORED,
			g_two VARCHAR(20) AS (lower(two)) VIRTUAL,
			g_two2 VARCHAR(40) AS (concat('x''', g_two)) VIRTUAL,
			g_doc VARCHAR(20) AS (json_unquote(json_extract(doc, '$.a'))) VIRTUAL,
			g_free VARCHAR(20) AS (lower(free)) VIRTUAL,
			UNIQUE KEY uq_one (g_one), UNIQUE KEY uq_two (g_two2), UNIQUE KEY uq_doc (g_doc), KEY ix_free (g_free))`)
	}
	if functional && tidb {
		// A real column named NULL: TiDB writes the string "NULL" as the
		// COLUMN_NAME of an expression key part.
		mustExec(t, conn,
			"CREATE TABLE expr_uq (id INT PRIMARY KEY, one VARCHAR(20), free VARCHAR(20), `NULL` VARCHAR(20), "+
				"UNIQUE KEY uq_one ((lower(one))), UNIQUE KEY uq_null (`NULL`), KEY ix_free ((lower(free))))")
	} else if functional {
		mustExec(t, conn,
			`CREATE TABLE expr_uq (id INT PRIMARY KEY, one VARCHAR(20), free VARCHAR(20), doc JSON NULL,
			UNIQUE KEY uq_one ((concat('it''s \\ ', one))),
			UNIQUE KEY uq_doc ((cast(json_unquote(json_extract(doc, '$.a')) as char(20)))),
			KEY ix_free ((lower(free))))`)
	}
	cat, err := openSnapshot(t, cfg, db).MaskCatalog(context.Background(), []string{db})
	if err != nil {
		t.Fatalf("MaskCatalog: %v", err)
	}

	const fixed = "use: fixed\n    value: x"
	const paths = "paths:\n      $.a:\n        use: fixed\n        value: x"
	refused := func(table, column, body, index string) {
		t.Helper()
		err := resolveRule(t, cat, db, table, column, body)
		if err == nil || !strings.Contains(err.Error(), `unique index "`+index+`" reads it`) {
			t.Errorf("%s.%s: err = %v, want one of the unique index %q", table, column, err, index)
		}
	}
	allowed := func(table, column, body string) {
		t.Helper()
		if err := resolveRule(t, cat, db, table, column, body); err != nil {
			t.Errorf("%s.%s: %v, want none", table, column, err)
		}
	}

	if generated {
		refused("gen_uq", "one", fixed, "uq_one")
		refused("gen_uq", "two", fixed, "uq_two")
		refused("gen_uq", "doc", paths, "uq_doc")
		allowed("gen_uq", "one", fixed+"\n    checked: true")
		allowed("gen_uq", "free", fixed)
	}
	if functional {
		refused("expr_uq", "one", fixed, "uq_one")
		if tidb {
			err := resolveRule(t, cat, db, "expr_uq", "NULL", fixed)
			if err == nil || !strings.Contains(err.Error(), `part of the unique index "uq_null"`) {
				t.Errorf("expr_uq.NULL: err = %v, want one of the unique index %q", err, "uq_null")
			}
		} else {
			refused("expr_uq", "doc", paths, "uq_doc")
		}
		allowed("expr_uq", "one", fixed+"\n    checked: true")
		allowed("expr_uq", "free", fixed)
	}
}
