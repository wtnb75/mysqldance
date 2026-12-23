package writer

import (
	"strings"
	"testing"

	"mysqldance/internal/source"
)

// compareDef is a table with a text column of each kind of collation, ENUM and
// SET columns, a binary column and numbers.
func compareDef() source.TableDef {
	col := func(name, dataType, collation string) source.ColumnDef {
		return source.ColumnDef{Name: name, Type: dataType, DataType: dataType,
			CharacterSet: "utf8mb4", Collation: collation}
	}
	return source.TableDef{Columns: []source.ColumnDef{
		{Name: "id", Type: "int", DataType: "int"},
		{Name: "n", Type: "int", DataType: "int"},
		col("ci", "varchar", "utf8mb4_0900_ai_ci"),
		col("ci2", "char", "utf8mb4_general_ci"),
		col("bin", "varchar", "utf8mb4_bin"),
		col("cs", "text", "utf8mb4_0900_as_cs"),
		col("e", "enum", "utf8mb4_0900_ai_ci"),
		col("eb", "enum", "utf8mb4_bin"),
		col("eb2", "enum", "utf8mb4_bin"),
		col("sb", "set", "utf8mb4_bin"),
	}}
}

// checkBoth runs convertCheck for both targets.
func checkBoth(t *testing.T, clause string, judge func(t *testing.T, target, expr, reason string)) {
	t.Helper()
	def := compareDef()
	pgCols, env := pgCheckContext(def)
	for _, d := range []*viewDialect{sqliteDialect, pgDialect} {
		var expr, reason string
		if d.postgresql {
			expr, _, reason = convertCheck(d, env, clause, pgCols)
		} else {
			expr, _, reason = convertCheck(d, nil, clause, pgCols)
		}
		judge(t, d.target, expr, reason)
	}
}

func TestCheckComparisonsThatDifferAreRefused(t *testing.T) {
	const ci = "whose collation is case-insensitive"
	cases := []struct{ clause, reason string }{
		{"(`ci` = _utf8mb4'A')", ci},
		{"(`ci` <> _utf8mb4'A')", ci},
		{"`ci` != 'A'", ci},
		{"(`ci` in (_utf8mb4'A',_utf8mb4'B'))", ci},
		{"(`ci` not in (_utf8mb4'A'))", ci},
		{"`ci` not in ('A') and `id` > 0", ci},
		{"(_utf8mb4'A' = `ci`)", ci},
		{"(_utf8mb4'A' in (`bin`,`ci`))", ci},
		{"(`ci2` = `bin`)", ci},
		{"(upper(`ci`) = _utf8mb4'A')", ci},
		{"(_utf8mb4'A' = concat(`ci`,_utf8mb4'x'))", ci},
		{"((`ci`) = _utf8mb4'A')", ci},
		{"((`id` > 0) and (`ci` = _utf8mb4'A'))", ci},
		{"`id` > 0 and `ci` = 'A' or `n` > 0", ci},
		{"(case when (`id` > 0) then `ci` else _utf8mb4'A' end = _utf8mb4'A')", ci},
		{"(case `ci` when _utf8mb4'A' then 1 else 0 end = 1)", ci},
		{"(nullif(`ci`,_utf8mb4'A') is null)", ci},
		{"(`e` in (_utf8mb4'a',_utf8mb4'b'))", ci},

		{"(`eb` = 1)", "the ENUM column `eb` with a number"},
		{"(`e` > 1)", "the ENUM column `e` with a number"},
		{"(2 >= `eb`)", "the ENUM column `eb` with a number"},
		{"(`eb` <> -1)", "the ENUM column `eb` with a number"},
		{"(`eb` = `n`)", "the ENUM column `eb` with a number"},
		{"(`id` < `eb`)", "the ENUM column `eb` with a number"},
		{"(`eb` in (1,2))", "the ENUM column `eb` with a number"},
		{"(`eb` not in (1,2))", "the ENUM column `eb` with a number"},
		{"(`eb` between 1 and 2)", "the ENUM column `eb` with a number"},
		{"(`eb` not between _utf8mb4'a' and 2)", "the ENUM column `eb` with a number"},
		{"(`n` between `eb` and 5)", "the ENUM column `eb` with a number"},
		{"((`eb` + 0) = _utf8mb4'1')", "the ENUM column `eb` with a number"},
		{"(`sb` > 0)", "the SET column `sb` with a number"},
		{"(`e` = 1)", "the ENUM column `e` with a number"},
		{"(`eb` = (`id` is null))", "the ENUM column `eb` with a number"},
		{"((`id` > 0) = `eb`)", "the ENUM column `eb` with a number"},
		{"((`ci` = _utf8mb4'A') = 1)", ci},
	}
	for _, c := range cases {
		t.Run(c.clause, func(t *testing.T) {
			checkBoth(t, c.clause, func(t *testing.T, target, expr, reason string) {
				if reason == "" {
					t.Errorf("%s: converted to %q, want it refused", target, expr)
				} else if !strings.Contains(reason, c.reason) {
					t.Errorf("%s: reason = %q, want it to contain %q", target, reason, c.reason)
				}
			})
		})
	}
}

func TestCheckComparisonsThatAgreeAreOutput(t *testing.T) {
	for _, clause := range []string{
		"(`bin` = _utf8mb4'A')",
		"(`bin` in (_utf8mb4'A',_utf8mb4'B'))",
		"(`cs` <> _utf8mb4'A')",
		"(`id` = 1)",
		"(`n` in (1,2,3))",
		"(`id` <> `n`)",
		// A case-insensitive column that is not an operand of the comparison.
		"((`ci` is not null) and (`id` <> 0))",
		"`ci` is null or `n` = 1",
		"((`ci` is null) <> (`bin` is null))",
		"(if((`id` = 1),`ci`,_utf8mb4'') is not null)",
		// Only =, IN and <> are judged for a collation.
		"(`ci` > _utf8mb4'A')",
		"(`ci` like _utf8mb4'A%')",
		"(`ci` between _utf8mb4'A' and _utf8mb4'B')",
		// An ENUM or SET compared with its labels.
		"(`eb` = _utf8mb4'a')",
		"(`eb` in (_utf8mb4'a',_utf8mb4'b'))",
		"((`eb` <> _utf8mb4'a') and (`id` > 0))",
		"`eb` = 'a' and `n` > 0",
		"(`eb` = `eb2`)",
		// The result of a condition is not the value of the column in it.
		"((`eb` = _utf8mb4'a') = (`n` > 0))",
		"((`eb` = _utf8mb4'a') = 1)",
		"((`id` > 0) <> (`eb` in (_utf8mb4'a')))",
		"(`eb` > _utf8mb4'a')",
		"(`sb` = _utf8mb4'a,b')",
	} {
		t.Run(clause, func(t *testing.T) {
			checkBoth(t, clause, func(t *testing.T, target, _, reason string) {
				if reason != "" {
					t.Errorf("%s: refused: %s", target, reason)
				}
			})
		})
	}
}

// The writers report the reason and leave the constraint out.
func TestCheckComparisonWarnings(t *testing.T) {
	s := pgSchema()
	def := s.Defs["child"]
	def.ForeignKeys = nil
	def.Columns = append(def.Columns, compareDef().Columns[2])
	def.Checks = []source.CheckDef{{Name: "ck_ci", Clause: "(`ci` in (_utf8mb4'A'))", Enforced: true}}
	s.Defs["child"] = def
	const want = "table `child`: CHECK constraint `ck_ci` is not output: it compares the column `ci`, whose collation is case-insensitive"

	got, warns, err := writeConstraintsText(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "ck_ci") || !containsAny(warns, want) {
		t.Errorf("PostgreSQL: warnings %q, output:\n%s", warns, got)
	}
}
