package writer

import (
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/source"
)

// pgScopeEnv has a boolean column t.flag and a generated column t.gen, and
// integer columns of the same names in u.
func pgScopeEnv() pgViewEnv {
	col := func(name, typ, dataType string) source.ColumnDef {
		return source.ColumnDef{Name: name, Type: typ, DataType: dataType}
	}
	num := func(name string) source.ColumnDef { return col(name, "int", "int") }
	flag := col("flag", "tinyint(1)", "tinyint")
	gen := num("gen")
	gen.Generated = true
	return newPGViewEnv(map[string]source.TableDef{
		"t": {Columns: []source.ColumnDef{num("id"), num("a"), flag, gen}},
		"w": {Columns: []source.ColumnDef{num("id")}},
		"u": {Columns: []source.ColumnDef{num("id"), num("t_id"), num("a"), num("flag"), num("gen")}},
	})
}

func TestConvertPostgresViewResolvesColumns(t *testing.T) {
	env := pgScopeEnv()
	tests := []struct {
		name   string
		body   string
		reason string // "" when the view is converted
	}{
		{name: "n1 integer column in arithmetic",
			body: "select (`u`.`flag` + 1) AS `n` from `u`"},
		{name: "n2 integer column compared with a number",
			body: "select `u`.`id` AS `id` from `u` where (`u`.`flag` = 1)"},
		{name: "n3 column named like a generated column of another table",
			body: "select `u`.`gen` AS `gen` from `u`"},
		{name: "n5 alias of a table with an integer column",
			body: "select (`x`.`flag` + 1) AS `n` from `u` `x`"},
		{name: "n6 aggregate of an integer column",
			body: "select sum(`u`.`flag`) AS `n` from `u`"},
		{name: "n4 generated column",
			body: "select `t`.`gen` AS `gen` from `t`", reason: "generated column"},
		{name: "n7 boolean column in arithmetic",
			body: "select (`t`.`flag` + 1) AS `n` from `t`", reason: "boolean"},
		{name: "alias of a table with a boolean column",
			body: "select (`x`.`flag` + 1) AS `n` from `t` `x`", reason: "boolean"},
		{name: "alias with AS",
			body: "select (`x`.`flag` + 1) AS `n` from `u` as `x`"},
		{name: "an alias wins over the table of the same name",
			body: "select (`t`.`flag` + 1) AS `n` from `u` `t`"},
		{name: "the name of an aliased table is not a qualifier",
			body: "select (`u`.`flag` + 1) AS `n` from `u` `x`", reason: "boolean"},
		{name: "joined tables in parentheses",
			body: "select (`u`.`flag` + 1) AS `n`,`x`.`flag` AS `f` from (`t` `x` join `u` on((`x`.`id` = `u`.`t_id`))) where (`u`.`flag` = 1)"},
		{name: "join condition",
			body: "select `t`.`id` AS `id` from (`t` left join `u` on(((`u`.`t_id` = `t`.`id`) and (`u`.`flag` = 1))))"},
		{name: "join after a condition with a comma",
			body: "select (`w`.`flag` + 1) AS `n` from ((`t` join `u` on((`t`.`id` = coalesce(`u`.`t_id`,0)))) join `u` `w` on((`w`.`id` = `t`.`id`)))"},
		{name: "boolean column of a joined table",
			body: "select (`t`.`flag` + 1) AS `n` from (`u` join `t` on((`t`.`id` = `u`.`t_id`)))", reason: "boolean"},
		{name: "column of a view",
			body: "select `v_flag`.`flag` AS `f` from `v_flag` where (`v_flag`.`flag` = 1)", reason: "boolean"},
		{name: "column that the table does not have",
			body: "select (`w`.`flag` + 1) AS `n` from `w`", reason: "boolean"},
		{name: "table of another database",
			body: "select (`u`.`flag` + 1) AS `n` from `other`.`u`", reason: "boolean"},
		{name: "derived table",
			body: "select (`x`.`flag` + 1) AS `n` from (select `u`.`flag` AS `flag` from `u`) `x`", reason: "boolean"},
		{name: "derived table named like a table",
			body: "select (`u`.`flag` + 1) AS `n` from (select `t`.`flag` AS `flag` from `t`) `u`", reason: "boolean"},
		{name: "column inside a subquery",
			body: "select `t`.`id` AS `id` from `t` where `t`.`id` in (select `u`.`t_id` from `u` where (`u`.`flag` = 1))", reason: "boolean"},
		{name: "outer column referenced inside a subquery",
			body: "select `u`.`id` AS `id` from `u` where exists(select 1 from `t` where (`u`.`flag` = 1))", reason: "boolean"},
		{name: "outer column beside a subquery",
			body: "select (`u`.`flag` + 1) AS `n` from `u` where `u`.`id` in (select `t`.`id` from `t`)"},
		{name: "an ambiguous qualifier",
			body: "select (`u`.`flag` + 1) AS `n` from (`u` join `u` on((1 = 1)))", reason: "boolean"},
		{name: "union branches resolve the same alias apart",
			body: "select (`x`.`flag` + 1) AS `n` from `u` `x` union select `x`.`id` AS `n` from `t` `x`"},
		{name: "union branch with the boolean table",
			body: "select (`x`.`flag` + 1) AS `n` from `u` `x` union select (`x`.`flag` + 1) AS `n` from `t` `x`", reason: "boolean"},
		{name: "union branch with the boolean table first",
			body: "select (`x`.`flag` + 1) AS `n` from `t` `x` union all select (`x`.`flag` + 1) AS `n` from `u` `x`", reason: "boolean"},
		{name: "union branch with a generated column",
			body: "select `x`.`gen` AS `n` from `u` `x` union select `x`.`gen` AS `n` from `t` `x`", reason: "generated column"},
		{name: "where group having order and limit end the tables",
			body: "select `u`.`flag` AS `f`,sum(`u`.`flag`) AS `n` from `u` where (`u`.`flag` = 1) group by `u`.`flag` having (sum(`u`.`flag`) > 1) order by (`u`.`flag` + 1) limit 1"},
		{name: "IN a subquery that may give a boolean",
			body: "select `u`.`id` AS `id` from `u` where `u`.`flag` in (select `t`.`flag` from `t`)", reason: "IN or BETWEEN"},
		{name: "NOT IN a subquery",
			body: "select `u`.`id` AS `id` from `u` where (`u`.`flag` not in (select `t`.`flag` from `t`))", reason: "IN or BETWEEN"},
		{name: "generated column name IN a subquery",
			body: "select `u`.`id` AS `id` from `u` where `u`.`gen` in (select `t`.`flag` from `t`)", reason: "IN or BETWEEN"},
		{name: "IN a list with a column",
			body: "select (`u`.`flag` in (`t`.`flag`,2)) AS `n` from (`u` join `t`)", reason: "IN or BETWEEN"},
		{name: "BETWEEN with a column",
			body: "select (`u`.`flag` between `t`.`flag` and 5) AS `n` from (`u` join `t`)", reason: "IN or BETWEEN"},
		{name: "BETWEEN with a column as the upper bound",
			body: "select (`u`.`flag` not between 0 and `t`.`flag`) AS `n` from (`u` join `t`)", reason: "IN or BETWEEN"},
		{name: "IN a list of numbers",
			body: "select (`u`.`flag` in (0,1)) AS `n`,`u`.`id` AS `id` from `u`"},
		{name: "BETWEEN numbers",
			body: "select `u`.`id` AS `id` from `u` where ((`u`.`flag` between 0 and 5) and (`u`.`id` > 0))"},
		{name: "IN true and false",
			body: "select `u`.`id` AS `id` from `u` where (`u`.`flag` in (true,false))", reason: "IN or BETWEEN"},
		{name: "BETWEEN false and true",
			body: "select `u`.`id` AS `id` from `u` where (`u`.`flag` between false and true)", reason: "IN or BETWEEN"},
		{name: "IN a subquery without a column",
			body: "select `u`.`id` AS `id` from `u` where `u`.`flag` in (select (1 = 1))", reason: "IN or BETWEEN"},
		{name: "BETWEEN with arithmetic after the upper bound",
			body: "select `u`.`id` AS `id` from `u` where `u`.`flag` between 0 and 5 + `u`.`id`", reason: "IN or BETWEEN"},
		{name: "IN negative literals and NULL",
			body: "select `u`.`id` AS `id` from `u` where (`u`.`flag` in (-(1),2,NULL))"},
		{name: "BETWEEN numbers without parentheses before and",
			body: "select `u`.`id` AS `id` from `u` where `u`.`flag` between -(1) and 5 and `u`.`id` > 0"},
		{name: "BETWEEN numbers without parentheses in the list",
			body: "select `u`.`flag` between 0 and 5 AS `n`,`u`.`id` AS `id` from `u`"},
		{name: "arithmetic with a subquery on the right",
			body: "select (`u`.`flag` + (select `t`.`flag` from `t` limit 1)) AS `n` from `u`", reason: "may be a boolean"},
		{name: "arithmetic with a subquery on the left",
			body: "select ((select `t`.`flag` from `t` limit 1) - `u`.`flag`) AS `n` from `u`", reason: "may be a boolean"},
		{name: "arithmetic with TRUE",
			body: "select (`u`.`flag` + true) AS `n` from `u`", reason: "may be a boolean"},
		{name: "arithmetic with FALSE on the left",
			body: "select (false * `u`.`flag`) AS `n` from `u`", reason: "may be a boolean"},
		{name: "arithmetic with a CASE",
			body: "select (`u`.`flag` + (case when 1 then `t`.`flag` end)) AS `n` from (`u` join `t`)", reason: "may be a boolean"},
		{name: "arithmetic with IF",
			body: "select (`u`.`flag` + if(1,`t`.`flag`,0)) AS `n` from (`u` join `t`)", reason: "may be a boolean"},
		{name: "arithmetic with a nested integer expression",
			body: "select (`u`.`flag` + (`u`.`a` * -(2))) AS `n` from `u`"},
		{name: "unary minus",
			body: "select -(`u`.`flag`) AS `n`,(- `u`.`flag` + 1) AS `m` from `u`"},
		{name: "COALESCE with TRUE",
			body: "select coalesce(`u`.`flag`,true) AS `n` from `u`", reason: "may be a boolean"},
		{name: "NULLIF with a subquery",
			body: "select nullif(`u`.`flag`,(select `t`.`flag` from `t`)) AS `n` from `u`", reason: "may be a boolean"},
		{name: "IFNULL with a number",
			body: "select ifnull(`u`.`flag`,0) AS `n` from `u`"},
		{name: "subquery in a parenthesized UNION",
			body:   "select `u`.`id` AS `id` from `u` where `u`.`id` in ((select 1 from `w`) union select `u`.`flag` from `t` `u` where (`u`.`flag` = 1))",
			reason: "boolean"},
		{name: "expression that starts with a subquery",
			body: "select `u`.`id` AS `id` from `u` where ((select 1) = `u`.`flag`)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _, reason := convertPostgresView("v", viewHead+tc.body, env)
			if tc.reason == "" {
				if reason != "" || got == "" {
					t.Fatalf("refused: %s", reason)
				}
				return
			}
			if !strings.Contains(reason, tc.reason) || got != "" {
				t.Errorf("got %q, reason %q, want a refusal containing %q", got, reason, tc.reason)
			}
		})
	}
}

func TestPGSelects(t *testing.T) {
	toks, reason := lexView("select 1 from (`t` `x` join `u` on((`x`.`id` = `u`.`id`))) union select 1 from (select 1) `d`,`u`", "PostgreSQL")
	if reason != "" {
		t.Fatal(reason)
	}
	var got []map[string]string
	for _, b := range pgSelects(sigOf(toks)) {
		got = append(got, b.Tables)
	}
	// The empty name is a qualifier that stands for no table (a derived table).
	want := []map[string]string{{"x": "t", "u": "u"}, {"d": "", "u": "u"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
}

// The parentheses around a branch are not part of it, so its tables are read.
func TestPGSelectsInParentheses(t *testing.T) {
	toks, reason := lexView("(select 1 from `t`) union all (select 1 from `u` `x` union (select 1 from `w`)) order by 1", "PostgreSQL")
	if reason != "" {
		t.Fatal(reason)
	}
	var got []map[string]string
	for _, b := range pgSelects(sigOf(toks)) {
		got = append(got, b.Tables)
	}
	want := []map[string]string{{"t": "t"}, {"x": "u"}, {"w": "w"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
}
