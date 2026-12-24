package writer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
)

// pgMixedEnv has two boolean columns in t (flag, ok), and in u integer columns,
// one of them named like a boolean column of t.
func pgMixedEnv() pgViewEnv {
	num := func(name string) source.ColumnDef { return source.ColumnDef{Name: name, Type: "int", DataType: "int"} }
	boolean := func(name string) source.ColumnDef {
		return source.ColumnDef{Name: name, Type: "tinyint(1)", DataType: "tinyint"}
	}
	return newPGViewEnv(map[string]source.TableDef{
		"t": {Columns: []source.ColumnDef{num("id"), num("a"), boolean("flag"), boolean("ok"),
			{Name: "name", Type: "text", DataType: "text"}}},
		"u": {Columns: []source.ColumnDef{num("id"), num("a"), num("flag")}},
		"n": {Columns: []source.ColumnDef{num("id"), {Name: "price", Type: "decimal(10,2)", DataType: "decimal"},
			{Name: "ratio", Type: "double", DataType: "double"}, {Name: "label", Type: "varchar(20)", DataType: "varchar"}}},
	})
}

// What becomes of a view that mixes a boolean column and another type.
const (
	viewRefused = iota
	viewOutput
	viewCautioned
)

type pgMixedCase struct {
	name string
	body string
	want int
}

// runPGMixedCases converts each body as a view over pgMixedEnv. The reason of a
// refused view holds refusal.
func runPGMixedCases(t *testing.T, refusal string, tests []pgMixedCase) {
	t.Helper()
	env := pgMixedEnv()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmt, caution, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tt.body, env)
			mayRefuse := false
			for _, c := range caution {
				mayRefuse = mayRefuse || strings.HasPrefix(c, pgMayRefusePrefix)
			}
			if tt.want == viewRefused {
				if stmt != "" || !strings.Contains(reason, "boolean column") || !strings.Contains(reason, refusal) ||
					!strings.Contains(reason, "PostgreSQL does not allow") {
					t.Errorf("reason = %q, stmt = %q, want a refusal", reason, stmt)
				}
				return
			}
			if reason != "" || stmt == "" {
				t.Fatalf("not output: %s", reason)
			}
			if mayRefuse != (tt.want == viewCautioned) {
				t.Errorf("caution = %q, want a may-refuse caution: %v", caution, tt.want == viewCautioned)
			}
		})
	}
}

// The shapes of design section 21.3 that mix a boolean column and a number: the
// refused ones, the ones that are output, and the ones PostgreSQL may refuse.
func TestConvertPostgresViewMixedBoolean(t *testing.T) {
	const from = " from `t`"
	const joined = " from (`t` join `u` on((`t`.`id` = `u`.`id`)))"
	runPGMixedCases(t, "", []pgMixedCase{
		{"c1", "select (case when (`t`.`a` > 1) then `t`.`flag` else 1 end) AS `v`" + from, viewRefused},
		{"c2", "select (case when (`t`.`a` > 1) then 1 else `t`.`flag` end) AS `v`" + from, viewRefused},
		{"c3", "select (case when `t`.`flag` then 1 else 0 end) AS `v`" + from, viewOutput},
		{"c4", "select (case when (`t`.`a` > 1) then `t`.`flag` else `t`.`ok` end) AS `v`" + from, viewOutput},
		{"u1", "select `t`.`flag` AS `v` from `t` union select `u`.`a` AS `a` from `u`", viewRefused},
		{"u2", "select `t`.`flag` AS `v` from `t` union select 1 AS `1` from `u`", viewRefused},
		{"u3", "select `t`.`flag` AS `v` from `t` union all select `t`.`ok` AS `ok` from `t`", viewOutput},
		{"u4", "select `u`.`a` AS `v` from `u` union select `t`.`flag` AS `flag` from `t`", viewRefused},
		{"u5", "select `t`.`a` AS `v` from `t` union select `u`.`a` AS `a` from `u`", viewOutput},
		{"u6", "select `t`.`flag` AS `v` from `t` union select `u`.`flag` AS `flag` from `u`", viewRefused},
		{"k1", "select `t`.`id` AS `id` from (`t` join `u` on((`t`.`flag` = `u`.`flag`)))", viewRefused},
		{"k2", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` = `t`.`ok`)", viewOutput},
		{"k3", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` = `t`.`a`)", viewRefused},
		{"k4", "select `t`.`id` AS `id`" + joined + " where (`t`.`flag` <> `u`.`a`)", viewRefused},
		{"k5", "select `t`.`id` AS `id`" + joined + " where (`u`.`a` = `t`.`flag`)", viewRefused},

		{"IF() is a CASE", "select if((`t`.`a` > 1),`t`.`flag`,1) AS `v`" + from, viewRefused},
		{"nested CASE", "select (case when (`t`.`a` > 1) then (case when (`t`.`a` > 2) then `t`.`flag` else 1 end) else NULL end) AS `v`" + from, viewRefused},
		{"second WHEN", "select (case when (`t`.`a` > 1) then `t`.`flag` when (`t`.`a` > 0) then `t`.`a` end) AS `v`" + from, viewRefused},
		{"a negative number", "select (case when (`t`.`a` > 1) then `t`.`flag` else -(1) end) AS `v`" + from, viewRefused},
		{"a text column", "select (case when (`t`.`a` > 1) then `t`.`flag` else `t`.`name` end) AS `v`" + from, viewRefused},
		{"NULL branch", "select (case when (`t`.`a` > 1) then `t`.`flag` else NULL end) AS `v`" + from, viewOutput},
		{"TRUE and FALSE branches", "select (case when (`t`.`a` > 1) then TRUE when (`t`.`a` > 0) then `t`.`flag` else FALSE end) AS `v`" + from, viewOutput},
		{"simple CASE operand is no branch", "select (case `t`.`a` when 1 then `t`.`flag` end) AS `v`" + from, viewOutput},
		{"third UNION branch, second column", "select `t`.`id` AS `id`,`t`.`flag` AS `flag` from `t` union select `t`.`id` AS `id`,`t`.`ok` AS `ok` from `t` union all select `u`.`id` AS `id`,`u`.`a` AS `a` from `u`", viewRefused},
		{"UNION with a number and no FROM", "select `t`.`flag` AS `v` from `t` union select 0 AS `0`", viewRefused},
		{"UNION DISTINCT with ORDER BY", "select distinct `t`.`flag` AS `v` from `t` union select `u`.`a` AS `a` from `u` order by `v`", viewRefused},
		{"NULL in a UNION", "select `t`.`flag` AS `v` from `t` union select NULL AS `NULL` from `u`", viewOutput},
		{"aliased tables", "select `x`.`id` AS `id` from (`t` `x` join `u` `y` on((`x`.`flag` = `y`.`flag`)))", viewRefused},
		{"an integer column named like a boolean one", "select (case when (`u`.`a` > 1) then `u`.`flag` else 1 end) AS `v` from `u`", viewOutput},
		{"parenthesized first item", "select (`t`.`id` + 1) AS `id`,`t`.`flag` AS `f` from `t` union select `u`.`id` AS `id`,`u`.`a` AS `a` from `u`", viewRefused},
		{"parenthesized first item in a later branch", "select `t`.`id` AS `id`,`t`.`flag` AS `f` from `t` union all select (`u`.`id` + 1) AS `id`,`u`.`a` AS `a` from `u`", viewRefused},
		{"parenthesized first item after DISTINCT", "select distinct (`t`.`id` + 1) AS `id`,`t`.`flag` AS `f` from `t` union select `u`.`id` AS `id`,`u`.`a` AS `a` from `u`", viewRefused},
		{"CASE as the first item", "select (case when (`t`.`a` > 1) then 1 else 0 end) AS `c`,`t`.`flag` AS `f` from `t` union select `u`.`id` AS `id`,`u`.`a` AS `a` from `u`", viewRefused},
		{"comparison as the first item", "select (0 <> `t`.`a`) AS `c`,`t`.`flag` AS `f` from `t` union select (0 <> `u`.`a`) AS `c`,`u`.`a` AS `a` from `u`", viewRefused},
		{"parenthesized UNION branch", "select `t`.`flag` AS `v` from `t` union (select `u`.`a` AS `a` from `u` limit 1)", viewRefused},
		{"boolean only in a parenthesized first branch", "(select `t`.`flag` AS `v` from `t` limit 1) union select `u`.`a` AS `a` from `u`", viewRefused},
		{"boolean only in a parenthesized later branch", "select `u`.`a` AS `v` from `u` union (select `t`.`flag` AS `flag` from `t`)", viewRefused},
		{"both branches parenthesized", "(select `u`.`a` AS `v` from `u`) union (select `t`.`flag` AS `flag` from `t`)", viewRefused},
		{"UNION ALL with parentheses", "select 1 AS `v` union all (select `t`.`flag` AS `flag` from `t`)", viewRefused},
		{"nested UNION in parentheses", "select `u`.`a` AS `v` from `u` union (select NULL AS `NULL` union (select `t`.`flag` AS `flag` from `t`))", viewRefused},
		{"ORDER BY after a parenthesized branch", "select `u`.`a` AS `v` from `u` union (select `t`.`flag` AS `flag` from `t`) order by `v` limit 1", viewRefused},
		{"parenthesized boolean branches", "(select `t`.`flag` AS `v` from `t` limit 1) union all (select `t`.`ok` AS `ok` from `t` limit 1)", viewOutput},
		{"parenthesized boolean and plain boolean", "select `t`.`flag` AS `v` from `t` union (select `t`.`ok` AS `ok` from `t` limit 1) order by `v`", viewOutput},
		{"comparison in a parenthesized branch", "select 1 AS `v` union (select `t`.`id` AS `id` from `t` where (`t`.`flag` = `t`.`a`))", viewRefused},
		{"a predicate after the column is one operand", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` = `t`.`a` in (1,2))", viewCautioned},
		{"a predicate before the comparison", "select `t`.`id` AS `id`" + from + " where (`t`.`a` in (1) = `t`.`flag`)", viewCautioned},
		{"arithmetic is not a column", "select `t`.`id` AS `id`" + joined + " where (`t`.`flag` = `u`.`a` + `u`.`id`)", viewCautioned},

		{"CASE with a function", "select (case when (`t`.`a` > 1) then `t`.`flag` else abs(`t`.`a`) end) AS `v`" + from, viewCautioned},
		{"CASE with a condition", "select (case when (`t`.`a` > 1) then `t`.`flag` else (`t`.`a` > 0) end) AS `v`" + from, viewCautioned},
		{"UNION with an expression", "select `t`.`flag` AS `v` from `t` union select (`u`.`a` > 0) AS `v` from `u`", viewCautioned},
		{"comparison with an expression", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` = (`t`.`a` > 0))", viewCautioned},
		{"comparison with a function", "select `t`.`id` AS `id`" + from + " where (abs(`t`.`a`) = `t`.`flag`)", viewCautioned},
		{"comparison with a subquery", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` = (select `u`.`a` from `u`))", viewCautioned},
		{"comparison with a view column", "select `t`.`id` AS `id` from (`t` join `v` on((`t`.`flag` = `v`.`x`)))", viewCautioned},
		{"view columns alone are not judged", "select `v`.`x` AS `x` from `v` union select `u`.`a` AS `a` from `u`", viewOutput},
	})
}

// The caution that PostgreSQL may refuse a view is a warning of its own, apart
// from the one about results that differ.
func TestPostgresViewMayRefuseWarning(t *testing.T) {
	env := pgMixedEnv()
	sc := Schema{Views: []schemafile.View{{Name: "v", Create: "CREATE VIEW `v` AS select `t`.`id` AS `id` from `t` where (`t`.`flag` = (`t`.`a` > 0))"}}}
	var out strings.Builder
	var warnings []string
	writeViews(&out, sc, pgDialect, &env, map[string]string{}, func(format string, a ...any) {
		warnings = append(warnings, fmt.Sprintf(format, a...))
	})
	want := []string{"view `v` is output, but PostgreSQL may refuse it: " +
		"the boolean column `flag` is compared with a value whose type is not known"}
	if !reflect.DeepEqual(warnings, want) {
		t.Errorf("warnings = %q, want %q", warnings, want)
	}
}
