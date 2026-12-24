package writer

import (
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/schemafile"
)

// PostgreSQL takes only a boolean as a condition. A column that is not boolean
// and stands by itself in a condition is refused; one whose type is not known is
// output with a caution. The bodies are as MySQL 5.7 (the column as it is) and
// 8.4 (which adds "<> 0" except in IF and CASE) print them.
func TestConvertPostgresViewCondition(t *testing.T) {
	const (
		refused = iota
		output
		cautioned
	)
	const sel = "select `t`.`id` AS `id` from `t`"
	const joined = "select `t`.`id` AS `id` from (`t` join `u` on("
	tests := []struct {
		name string
		body string
		want int
	}{
		{"IF", "select if(`t`.`a`,1,0) AS `v` from `t`", refused},
		{"IF in parentheses", "select if((`t`.`a`),1,0) AS `v` from `t`", refused},
		{"CASE WHEN", "select (case when `t`.`a` then 1 else 0 end) AS `v` from `t`", refused},
		{"second WHEN", "select (case when (`t`.`a` > 1) then 1 when `t`.`a` then 2 end) AS `v` from `t`", refused},
		{"searched CASE in a simple one", "select (case `t`.`a` when 1 then (case when `t`.`a` then 1 end) end) AS `v` from `t`", refused},
		{"searched CASE after a simple one", "select (case when (case `t`.`a` when 1 then 2 end) then 1 when `t`.`a` then 2 end) AS `v` from `t`", refused},
		{"WHERE, 5.7", sel + " where `t`.`a`", refused},
		{"WHERE in parentheses", sel + " where (`t`.`a`)", refused},
		{"WHERE before GROUP BY", sel + " where `t`.`a` group by `t`.`id`", refused},
		{"HAVING", sel + " group by `t`.`id`,`t`.`a` having `t`.`a`", refused},
		{"ON", joined + "`u`.`a`))", refused},
		{"AND, left", sel + " where (`t`.`a` and `t`.`flag`)", refused},
		{"AND, right", sel + " where (`t`.`flag` and `t`.`a`)", refused},
		{"AND after a comparison", sel + " where ((`t`.`id` = 1) and `t`.`a`)", refused},
		{"OR, left", sel + " where (`t`.`a` or `t`.`flag`)", refused},
		{"OR, right", sel + " where (`t`.`flag` or `t`.`a`)", refused},
		{"AND in the SELECT list", "select (`t`.`a` and `t`.`flag`) AS `v` from `t`", refused},
		{"OR after a comparison in the SELECT list", "select ((`t`.`id` = 1) or `t`.`a`) AS `v` from `t`", refused},
		{"NOT, 5.7", sel + " where (not(`t`.`a`))", refused},
		{"NOT in the SELECT list", "select (not(`t`.`a`)) AS `v` from `t`", refused},
		{"after a BETWEEN", sel + " where ((`t`.`id` between 1 and 2) and `t`.`a`)", refused},
		{"after a bare BETWEEN", sel + " where (`t`.`id` between 1 and 2 and `t`.`a`)", refused},
		{"subquery beside", sel + " where (`t`.`a` and exists(select 1 AS `1` from `u`))", refused},
		{"later UNION branch", "select `t`.`id` AS `id` from `t` union select `u`.`id` AS `id` from `u` where `u`.`a`", refused},
		{"aliased table", "select `x`.`id` AS `id` from `u` `x` where `x`.`flag`", refused},
		{"parenthesized UNION branch", "select `t`.`id` AS `id` from `t` union (select `u`.`id` AS `id` from `u` where `u`.`a`)", refused},

		{"boolean IF", "select if(`t`.`flag`,1,0) AS `v` from `t`", output},
		{"boolean CASE WHEN", "select (case when `t`.`flag` then 1 else 0 end) AS `v` from `t`", output},
		{"boolean WHERE", sel + " where `t`.`flag`", output},
		{"boolean HAVING", sel + " group by `t`.`id`,`t`.`flag` having `t`.`flag`", output},
		{"boolean ON", "select `t`.`id` AS `id` from (`t` join `u` on(`t`.`flag`))", output},
		{"boolean AND, OR, NOT", sel + " where ((`t`.`flag` and `t`.`ok`) or (not(`t`.`flag`)))", output},
		{"<> 0", sel + " where (0 <> `t`.`a`)", output},
		{"= 0 for NOT", sel + " where ((0 = `t`.`a`) and (0 <> `t`.`a`))", output},
		{"simple CASE", "select (case `t`.`a` when `t`.`id` then 1 else `t`.`a` end) AS `v` from `t`", output},
		{"simple CASE in a searched one", "select (case when (`t`.`a` > 1) then (case `t`.`a` when `t`.`id` then 1 end) end) AS `v` from `t`", output},
		{"THEN and ELSE are no conditions", "select (case when `t`.`flag` then `t`.`a` else `t`.`id` end) AS `v` from `t`", output},
		{"second and third argument of IF", "select if(`t`.`flag`,`t`.`a`,`t`.`id`) AS `v` from `t`", output},
		{"BETWEEN bounds", sel + " where ((`t`.`id` between `t`.`a` and 3) and (`t`.`id` between 1 and `t`.`a`))", output},
		{"BETWEEN bounds before AND", sel + " where (`t`.`id` between 1 and `t`.`a` and `t`.`flag`)", output},
		{"compared before AND", sel + " where ((`t`.`a` = `t`.`id`) and `t`.`flag`)", output},
		{"compared without parentheses", sel + " where (`t`.`id` = `t`.`a` and `t`.`flag`)", output},
		{"IS NULL", sel + " where (`t`.`a` is null)", output},
		{"NOT IN", sel + " where (`t`.`a` not in (1,2))", output},
		{"IN list", sel + " where (`t`.`id` in (`t`.`a`) and `t`.`flag`)", output},
		{"argument of a function", sel + " where (abs(`t`.`a`) and `t`.`flag`)", output},
		{"NOT of a comparison", sel + " where (not((`t`.`a` = 1)))", output},
		{"selected", "select `t`.`a` AS `a`,(`t`.`a`) AS `b` from `t` order by `t`.`a`", output},

		{"CASE without parentheses as a BETWEEN bound", sel + " where `t`.`id` between case when `t`.`flag` then 1 else 2 end and `t`.`a`", output},
		{"nested CASE as a BETWEEN bound", sel + " where `t`.`id` between case when `t`.`flag` then case when `t`.`ok` then 1 end else 2 end and `t`.`a`", output},
		{"AND after a CASE bound", sel + " where `t`.`id` between case when `t`.`flag` then 1 end and 3 and `t`.`a`", refused},

		{"derived table", "select `d`.`a` AS `a` from (select `t`.`a` AS `a` from `t`) `d` where `d`.`a`", cautioned},
		{"inside a subquery", sel + " where exists(select 1 AS `1` from `u` where `u`.`a`)", cautioned},
		{"column of a view", "select `v`.`x` AS `x` from `v` where `v`.`x`", cautioned},
	}
	env := pgMixedEnv()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmt, caution, reason := convertPostgresView("w", "CREATE VIEW `w` AS "+tt.body, env)
			mayRefuse := false
			for _, c := range caution {
				mayRefuse = mayRefuse || strings.HasPrefix(c, pgMayRefusePrefix) && strings.Contains(c, "as a condition")
			}
			if tt.want == refused {
				if stmt != "" || !strings.Contains(reason, "as a condition") {
					t.Errorf("reason = %q, stmt = %q, want a refusal", reason, stmt)
				}
				return
			}
			if reason != "" || stmt == "" {
				t.Fatalf("not output: %s", reason)
			}
			if mayRefuse != (tt.want == cautioned) {
				t.Errorf("caution = %q, want a may-refuse caution: %v", caution, tt.want == cautioned)
			}
		})
	}
}

// XOR is not converted at all, so it needs no check of its operands.
func TestConvertPostgresViewXorConditionRefused(t *testing.T) {
	stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS select `t`.`id` AS `id` from `t` where (`t`.`a` xor `t`.`flag`)", pgMixedEnv())
	if stmt != "" || !strings.Contains(reason, "XOR") {
		t.Errorf("reason = %q, stmt = %q, want a refusal of XOR", reason, stmt)
	}
}

func TestPostgresViewConditionWarnings(t *testing.T) {
	env := pgMixedEnv()
	sc := Schema{Views: []schemafile.View{
		{Name: "v", Create: "CREATE VIEW `v` AS select if(`u`.`flag`,1,0) AS `x` from `u`"},
		{Name: "w", Create: "CREATE VIEW `w` AS select `d`.`a` AS `a` from (select `t`.`a` AS `a` from `t`) `d` where (`d`.`a` and `d`.`a`)"},
	}}
	var out strings.Builder
	var warnings []string
	writeViews(&out, sc, pgDialect, &env, map[string]string{}, func(format string, a ...any) {
		warnings = append(warnings, fmt.Sprintf(format, a...))
	})
	for _, want := range []string{
		"view `v` is not output: the column `flag`, which is not boolean, is used as a condition, which PostgreSQL does not allow",
		"view `w` is output, but PostgreSQL may refuse it: the column `a` is used as a condition and its type is not known",
	} {
		found := false
		for _, w := range warnings {
			found = found || w == want
		}
		if !found {
			t.Errorf("warnings = %q, want %q", warnings, want)
		}
	}
}
