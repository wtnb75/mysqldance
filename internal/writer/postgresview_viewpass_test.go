package writer

import (
	"strings"
	"testing"
)

// The view z passes columns of each kind through: integer (a, and flag, which is
// named like a boolean column of t), DECIMAL, DOUBLE and VARCHAR, and one
// expression (nxt).
const pgPassBase = "select `t`.`id` AS `id`,`t`.`a` AS `a`,`n`.`price` AS `price`,`n`.`ratio` AS `ratio`," +
	"`n`.`label` AS `label`,`u`.`flag` AS `flag`,(`t`.`a` + 1) AS `nxt` " +
	"from ((`t` join `n` on((`t`.`id` = `n`.`id`))) join `u` on((`t`.`id` = `u`.`id`)))"

type pgPassCase struct {
	name string
	body string
	want int
	// reason is a part of the warning of a refused view.
	reason string
}

// runPGPassCases converts each body as the view a over the views of chain, each
// of which is read by the one before it.
func runPGPassCases(t *testing.T, chain [][2]string, tests []pgPassCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			views := append([][2]string{{"a", tt.body}}, chain...)
			deps := map[string][]string{}
			for i := range views[:len(views)-1] {
				deps[views[i][0]] = []string{views[i+1][0]}
			}
			out, warnings := writePGViews(views, deps)
			for _, v := range chain {
				if !strings.Contains(out, `CREATE VIEW "`+v[0]+`" AS`) {
					t.Fatalf("%s is not output: %s", v[0], warnings)
				}
			}
			written := strings.Contains(out, `CREATE VIEW "a" AS`)
			if tt.want == viewRefused {
				if written || !strings.Contains(warnings, "view `a` is not output: ") || !strings.Contains(warnings, tt.reason) {
					t.Errorf("want a refusal with %q\nout: %s\nwarnings: %s", tt.reason, out, warnings)
				}
				return
			}
			mayRefuse := strings.Contains(warnings, "view `a` is output, but PostgreSQL may refuse it")
			if !written || mayRefuse != (tt.want == viewCautioned) {
				t.Errorf("want output, may-refuse caution %v\nout: %s\nwarnings: %s", tt.want == viewCautioned, out, warnings)
			}
		})
	}
}

// A column of a view that passes a column of a table through, whatever its type,
// is judged like that column of the table (design section 21.6).
func TestPostgresViewThroughViewNotBoolean(t *testing.T) {
	const (
		joined    = "select `z`.`id` AS `id` from (`z` join `t` on((`z`.`id` = `t`.`id`)))"
		condition = "which is not boolean, is used as a condition"
	)
	other := func(name string) string { return "the column `" + name + "` of the view `z`, which is not boolean" }
	var tests []pgPassCase
	for _, c := range []string{"a", "price", "ratio", "label"} {
		tests = append(tests,
			pgPassCase{c + " = boolean", joined + " where (`z`.`" + c + "` = `t`.`flag`)", viewRefused, other(c)},
			pgPassCase{"boolean <> " + c, joined + " where (`t`.`flag` <> `z`.`" + c + "`)", viewRefused, other(c)})
	}
	tests = append(tests, []pgPassCase{
		{"CASE branches", "select (case when (`z`.`id` > 1) then `z`.`a` else `t`.`flag` end) AS `v` from (`z` join `t` on((`z`.`id` = `t`.`id`)))", viewRefused, other("a")},
		{"IF() branches", "select if((`z`.`id` > 1),`t`.`flag`,`z`.`price`) AS `v` from (`z` join `t` on((`z`.`id` = `t`.`id`)))", viewRefused, other("price")},
		{"BETWEEN", joined + " where (`z`.`a` between `t`.`flag` and 2)", viewRefused, other("a")},
		{"UNION", "select `z`.`a` AS `v` from `z` union select `t`.`flag` AS `flag` from `t`", viewRefused, other("a")},
		{"IF() condition", "select if(`z`.`a`,1,0) AS `v` from `z`", viewRefused, "the column `a` of the view `z`, " + condition},
		{"WHERE", "select `z`.`id` AS `id` from `z` where `z`.`label`", viewRefused, "the column `label` of the view `z`, " + condition},
		{"two integer columns", "select `z`.`id` AS `id` from `z` where (`z`.`a` = `z`.`id`)", viewOutput, ""},
		{"an integer column and a number", "select (`z`.`a` + 1) AS `v` from `z` where (`z`.`a` = 1)", viewOutput, ""},
		{"an expression column next to a boolean", joined + " where (`z`.`nxt` = `t`.`flag`)", viewCautioned, ""},
		// z.flag is an integer named like a boolean column of t. These are output
		// as before.
		{"shared name, selected", "select `z`.`flag` AS `flag` from `z` order by `z`.`flag`", viewOutput, ""},
		{"shared name, compared with a column", "select `z`.`id` AS `id` from `z` where (`z`.`flag` = `z`.`a`)", viewOutput, ""},
		// Refused by the name before, although PostgreSQL accepts them.
		{"shared name, compared with a number", "select `z`.`id` AS `id` from `z` where (`z`.`flag` = 1)", viewOutput, ""},
		{"shared name, in arithmetic", "select (`z`.`flag` + 1) AS `v` from `z`", viewOutput, ""},
		{"shared name, IN", "select (`z`.`flag` in (1,2)) AS `v` from `z`", viewOutput, ""},
		// And these are refused, by the column of the view.
		{"shared name, compared with a boolean", joined + " where (`z`.`flag` = `t`.`flag`)", viewRefused, other("flag")},
		{"shared name, IN a subquery", "select (`z`.`flag` in (select `t`.`ok` from `t`)) AS `v` from `z`", viewRefused, "compared by IN or BETWEEN"},
	}...)
	runPGPassCases(t, [][2]string{{"z", pgPassBase}}, tests)
}

// The property passes through any number of views, under any name.
func TestPostgresViewThroughTwoViewsNotBoolean(t *testing.T) {
	runPGPassCases(t, [][2]string{
		{"m", "select `z`.`id` AS `id`,`z`.`label` AS `renamed` from `z`"},
		{"z", pgPassBase},
	}, []pgPassCase{
		{"compared with a boolean", "select `m`.`id` AS `id` from (`m` join `t` on((`m`.`renamed` = `t`.`flag`)))", viewRefused,
			"the column `renamed` of the view `m`, which is not boolean"},
	})
}

// A column of a UNION view is boolean when any branch is, not boolean when every
// branch passes a column that is not, and not recorded otherwise.
func TestPostgresViewThroughUnionColumns(t *testing.T) {
	const reader = "select `z`.`c` AS `c` from (`z` join `t` on((`z`.`c` = `t`.`flag`)))"
	const first = "select `t`.`a` AS `c` from `t` union all "
	for _, tt := range []struct {
		name, base, body string
		want             int
		reason           string
	}{
		{"boolean", "select NULL AS `c` union all select `t`.`flag` AS `flag` from `t`",
			"select (`z`.`c` + 1) AS `v` from `z`", viewRefused, "the boolean column `c` of the view `z`"},
		{"not boolean", first + "select `u`.`a` AS `a` from `u`", reader, viewRefused, "the column `c` of the view `z`, which is not boolean"},
		{"not boolean, parenthesised", first + "(select `u`.`a` AS `a` from `u`)", reader, viewRefused, "the column `c` of the view `z`, which is not boolean"},
		{"with a number", first + "select 1 AS `1`", reader, viewCautioned, ""},
		{"with NULL", first + "select NULL AS `NULL`", reader, viewCautioned, ""},
		{"with an expression", first + "select (`u`.`a` + 1) AS `x` from `u`", reader, viewCautioned, ""},
		{"a number alone", "select 1 AS `c`", reader, viewCautioned, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runPGPassCases(t, [][2]string{{"z", tt.base}}, []pgPassCase{{"reader", tt.body, tt.want, tt.reason}})
		})
	}
}
