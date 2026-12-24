package writer

import (
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/schemafile"
)

// writePGViews writes the views, given as name and body, with the dependencies
// deps, and returns the output and the warnings.
func writePGViews(views [][2]string, deps map[string][]string) (out, warnings string) {
	sc := Schema{ViewDeps: deps}
	for _, v := range views {
		sc.Views = append(sc.Views, schemafile.View{Name: v[0], Create: "CREATE VIEW `" + v[0] + "` AS " + v[1]})
	}
	env := pgMixedEnv()
	var b, w strings.Builder
	writeViews(&b, sc, pgDialect, &env, map[string]string{}, func(format string, a ...any) {
		w.WriteString(fmt.Sprintf(format, a...) + "\n")
	})
	return b.String(), w.String()
}

// A column of a view that passes a boolean column through is judged like the
// boolean column of a table (design section 21.3, v1 to v5). Each reading view
// is named to sort before the view it reads, so only the dependencies order them.
func TestPostgresViewThroughView(t *testing.T) {
	const (
		refused = iota
		output
		cautioned
	)
	// z is the view that is read: a boolean column under its own name and a new
	// one, an integer column and two expressions.
	const base = "select `t`.`id` AS `id`,`t`.`flag` AS `active`,`t`.`flag` AS `flag`,`t`.`a` AS `a`," +
		"(`t`.`a` > 0) AS `positive`,(`t`.`a` + 1) AS `next` from `t`"
	const from = " from `z`"
	tests := []struct {
		name string
		body string
		want int
	}{
		{"v1", "select `z`.`id` AS `id`" + from + " where (`z`.`active` = 1)", refused},
		{"v2", "select (`z`.`active` + 1) AS `v`" + from, refused},
		{"v3", "select `z`.`active` AS `active`,`z`.`flag` AS `flag`" + from, output},
		{"v4", "select sum(`z`.`active`) AS `v`" + from, refused},
		{"v5", "select `z`.`id` AS `id`" + from + " where (0 <> `z`.`active`)", refused},
		{"the column's own name", "select `z`.`id` AS `id`" + from + " where (`z`.`flag` = 1)", refused},
		{"an aliased view", "select (`x`.`active` + 1) AS `v` from `z` `x`", refused},
		{"compared with an integer column", "select `z`.`id` AS `id` from (`z` join `u` on((`z`.`active` = `u`.`a`)))", refused},
		{"compared with a boolean column", "select `z`.`id` AS `id` from (`z` join `t` on((`z`.`active` = `t`.`ok`)))", output},
		{"UNION with a number", "select `z`.`active` AS `v`" + from + " union select 1 AS `1`", refused},
		{"used as a condition", "select (case when `z`.`active` then 1 else 0 end) AS `v`" + from, output},
		{"an expression column as a number", "select (`z`.`next` + 1) AS `v`" + from, output},
		{"an expression column compared with a number", "select `z`.`id` AS `id`" + from + " where (`z`.`positive` = 1)", output},
		{"an expression column next to a boolean", "select `z`.`id` AS `id` from (`z` join `t` on((`t`.`flag` = `z`.`positive`)))", cautioned},
		{"an integer column passed through", "select (`z`.`a` + 1) AS `v`" + from, output},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, warnings := writePGViews([][2]string{{"a", tt.body}, {"z", base}}, map[string][]string{"a": {"z"}})
			written := strings.Contains(out, `CREATE VIEW "a" AS`)
			switch tt.want {
			case refused:
				if written || !strings.Contains(warnings, "view `a` is not output: the boolean column") {
					t.Errorf("not refused\nout: %s\nwarnings: %s", out, warnings)
				}
			default:
				mayRefuse := strings.Contains(warnings, "view `a` is output, but PostgreSQL may refuse it")
				if !written || mayRefuse != (tt.want == cautioned) {
					t.Errorf("want output, may-refuse caution %v\nout: %s\nwarnings: %s", tt.want == cautioned, out, warnings)
				}
			}
		})
	}
}

// The property passes from view to view, also when the column is renamed at each
// step, and from any side of a UNION.
func TestPostgresViewThroughTwoViews(t *testing.T) {
	bodies := map[string]string{
		"renamed":     "select `t`.`flag` AS `active` from `t`",
		"union":       "select `u`.`a` AS `active` from `u` where (`u`.`a` > 9) union all select NULL AS `NULL`",
		"later side":  "select NULL AS `active` union all select `t`.`flag` AS `flag` from `t`",
		"first side":  "select `t`.`flag` AS `active` from `t` union all select `t`.`ok` AS `ok` from `t`",
		"expressions": "select (`t`.`a` > 0) AS `active` from `t`",
	}
	for name, wantRefused := range map[string]bool{"renamed": true, "union": false, "later side": true, "first side": true, "expressions": false} {
		t.Run(name, func(t *testing.T) {
			out, warnings := writePGViews([][2]string{
				{"a", "select (`m`.`yes` + 1) AS `v` from `m`"},
				{"m", "select `z`.`active` AS `yes` from `z`"},
				{"z", bodies[name]},
			}, map[string][]string{"a": {"m"}, "m": {"z"}})
			if !strings.Contains(out, `CREATE VIEW "m" AS`) {
				t.Fatalf("m is not output: %s", warnings)
			}
			if got := !strings.Contains(out, `CREATE VIEW "a" AS`); got != wantRefused {
				t.Errorf("refused = %v, want %v\n%s", got, wantRefused, warnings)
			}
		})
	}
}

// A boolean column is refused next to IN, BETWEEN, COALESCE, IFNULL and NULLIF
// whatever the other operands are, through a view as in a table. PostgreSQL
// would accept most of these (design section 21.6).
func TestPostgresViewBooleanRefusedWithBooleans(t *testing.T) {
	const base = "select `t`.`flag` AS `active` from `t`"
	const list = "is used with IN or BETWEEN, whose other operands are not checked for their type"
	for _, tt := range []struct{ name, body, want string }{
		{"IN", "select (`z`.`active` in (true,false)) AS `v` from `z`", list},
		{"NOT IN a subquery", "select (`z`.`active` not in (select `t`.`ok` from `t`)) AS `v` from `z`", list},
		{"BETWEEN", "select (`z`.`active` between false and true) AS `v` from `z`", list},
		{"COALESCE", "select coalesce(`z`.`active`,false) AS `v` from `z`", "is used as an argument of COALESCE()"},
		{"IFNULL", "select ifnull(`z`.`active`,false) AS `v` from `z`", "is used as an argument of COALESCE()"},
		{"NULLIF", "select nullif(`z`.`active`,false) AS `v` from `z`", "is used as an argument of NULLIF()"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, warnings := writePGViews([][2]string{{"a", tt.body}, {"z", base}}, map[string][]string{"a": {"z"}})
			if strings.Contains(out, `CREATE VIEW "a" AS`) || !strings.Contains(warnings, tt.want) {
				t.Errorf("want a refusal with %q\nout: %s\nwarnings: %s", tt.want, out, warnings)
			}
		})
	}
}

// The reason names the view that the boolean column is read through: no table
// may have a column of that name.
func TestPostgresViewReasonNamesTheView(t *testing.T) {
	for _, tt := range []struct{ name, body string }{
		{"arithmetic", "select (`m`.`yes` + 1) AS `v` from `m`"},
		{"comparison with a column", "select `u`.`a` AS `a` from (`m` join `u` on((`m`.`yes` = `u`.`a`)))"},
		{"aliased", "select (`x`.`yes` + 1) AS `v` from `m` `x`"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, warnings := writePGViews([][2]string{
				{"a", tt.body},
				{"m", "select `z`.`active` AS `yes` from `z`"},
				{"z", "select `t`.`flag` AS `active` from `t`"},
			}, map[string][]string{"a": {"m"}, "m": {"z"}})
			const want = "view `a` is not output: the boolean column `yes` of the view `m` (TINYINT(1) becomes boolean)"
			if !strings.Contains(warnings, want) {
				t.Errorf("warnings lack %q:\n%s", want, warnings)
			}
		})
	}
}

// A boolean column in a parenthesised side of a UNION is seen, and the view
// column it passes to is boolean (design section 21.6).
func TestPostgresViewThroughParenthesisedUnion(t *testing.T) {
	out, warnings := writePGViews([][2]string{
		{"a", "select (`z`.`active` + 1) AS `v` from `z`"},
		{"z", "select NULL AS `active` union all (select `t`.`flag` AS `flag` from `t`)"},
	}, map[string][]string{"a": {"z"}})
	if !strings.Contains(out, `CREATE VIEW "z" AS`) {
		t.Errorf("z is not output: %s", warnings)
	}
	if strings.Contains(out, `CREATE VIEW "a" AS`) || !strings.Contains(warnings, "the boolean column `active` of the view `z`") {
		t.Errorf("a is not refused\nout: %s\nwarnings: %s", out, warnings)
	}
}
