package writer

import (
	"strings"
	"testing"
)

// A boolean column is allowed in IN, BETWEEN, COALESCE, IFNULL and NULLIF when
// every other operand is known to be boolean (a literal, NULL or a resolved
// boolean column), and refuses the rest (B-289).
func TestConvertPostgresViewBooleanOperands(t *testing.T) {
	env := pgMixedEnv()
	const from = " from `t`"
	output := []struct{ name, body string }{
		{"IN TRUE and FALSE", "select (`t`.`flag` in (true,false)) AS `v`" + from},
		{"NOT IN FALSE and NULL", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` not in (false,NULL))"},
		{"IN boolean column", "select (`t`.`flag` in (`t`.`ok`,true)) AS `v`" + from},
		{"IN a subquery", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (select `t`.`ok` from `t`))"},
		{"NOT IN a subquery", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` not in (select `t`.`ok` from `t`))"},
		{"BETWEEN FALSE and TRUE", "select (`t`.`flag` between false and true) AS `v`" + from},
		{"NOT BETWEEN", "select (`t`.`flag` not between false and true) AS `v`" + from},
		{"COALESCE", "select coalesce(`t`.`flag`,false) AS `v`" + from},
		{"IFNULL", "select ifnull(`t`.`flag`,true) AS `v`" + from},
		{"NULLIF", "select nullif(`t`.`flag`,false) AS `v`" + from},
		{"COALESCE with NULL", "select coalesce(`t`.`flag`,NULL) AS `v`" + from},
	}
	for _, tc := range output {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, env)
			if reason != "" || stmt == "" {
				t.Errorf("not output: %s", reason)
			}
		})
	}

	refused := []struct{ name, body, reason string }{
		{"IN with a number", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (true,1))", "IN or BETWEEN"},
		{"BETWEEN with a number", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` between false and 1)", "IN or BETWEEN"},
		{"IN with a non-boolean column", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (`t`.`ok`,`t`.`a`))", "IN or BETWEEN"},
		{"IN with a number column", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` between `t`.`a` and true)", "IN or BETWEEN"},
		{"IN with an expression", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (true,(`t`.`a` > 0)))", "IN or BETWEEN"},
		{"IN a subquery of an expression", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (select (`t`.`a` > 0) from `t`))", "IN or BETWEEN"},
		{"IN a subquery of an integer column", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (select `t`.`a` from `t`))", "IN or BETWEEN"},
		{"IN a subquery of two columns", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (select `t`.`flag`,`t`.`ok` from `t`))", "IN or BETWEEN"},
		{"IN a subquery with UNION", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (select `t`.`flag` from `t` union select `t`.`ok` from `t`))", "IN or BETWEEN"},
		{"IN a subquery with UNION ALL", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (select `t`.`flag` from `t` union all select `t`.`ok` from `t`))", "IN or BETWEEN"},
		{"COALESCE with a number", "select coalesce(`t`.`flag`,0) AS `v`" + from, "COALESCE()"},
		{"IFNULL with a number", "select ifnull(`t`.`flag`,1) AS `v`" + from, "COALESCE()"},
		{"NULLIF with a number", "select nullif(`t`.`flag`,0) AS `v`" + from, "NULLIF()"},
		{"COALESCE with a non-boolean column", "select coalesce(`t`.`flag`,`t`.`a`) AS `v`" + from, "COALESCE()"},
		{"COALESCE with an expression", "select coalesce(`t`.`flag`,abs(`t`.`a`)) AS `v`" + from, "COALESCE()"},
		{"COALESCE with a boolean expression", "select coalesce(`t`.`flag`,(`t`.`a` > 0)) AS `v`" + from, "COALESCE()"},
		{"unresolved column in IN", "select (`d`.`flag` in (true,false)) AS `v` from (select `u`.`a` AS `flag` from `u`) `d`", "IN or BETWEEN"},
		{"unresolved column in COALESCE", "select coalesce(`d`.`flag`,false) AS `v` from (select `u`.`a` AS `flag` from `u`) `d`", "COALESCE()"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, env)
			if stmt != "" || !strings.Contains(reason, tc.reason) || !strings.Contains(reason, "boolean") {
				t.Errorf("got stmt %q, reason %q, want refusal with %q", stmt, reason, tc.reason)
			}
		})
	}
}

// View-passed boolean columns get the same relaxation as table columns.
func TestPostgresViewBooleanOperandsThroughView(t *testing.T) {
	const base = "select `t`.`flag` AS `active`,`t`.`ok` AS `ok` from `t`"
	output := []struct{ name, body string }{
		{"IN", "select (`z`.`active` in (true,false)) AS `v` from `z`"},
		{"NOT IN", "select (`z`.`active` not in (false,NULL)) AS `v` from `z`"},
		{"IN a subquery", "select (`z`.`active` in (select `z`.`ok` from `z`)) AS `v` from `z`"},
		{"BETWEEN", "select (`z`.`active` between false and true) AS `v` from `z`"},
		{"COALESCE", "select coalesce(`z`.`active`,false) AS `v` from `z`"},
		{"IFNULL", "select ifnull(`z`.`active`,true) AS `v` from `z`"},
		{"NULLIF", "select nullif(`z`.`active`,false) AS `v` from `z`"},
	}
	for _, tc := range output {
		t.Run(tc.name, func(t *testing.T) {
			out, warnings := writePGViews([][2]string{{"a", tc.body}, {"z", base}}, map[string][]string{"a": {"z"}})
			if !strings.Contains(out, `CREATE VIEW "a" AS`) {
				t.Errorf("not output: %s", warnings)
			}
			if strings.Contains(warnings, "may refuse") {
				t.Errorf("unexpected caution: %s", warnings)
			}
		})
	}
}

// The result of a relaxed COALESCE, IFNULL or NULLIF is boolean: using it as a
// number is refused (B-289).
func TestConvertPostgresViewBooleanCallUsedAsNumber(t *testing.T) {
	env := pgMixedEnv()
	const from = " from `t`"
	refused := []struct{ name, body string }{
		{"comparison with a number", "select `t`.`id` AS `id`" + from + " where (coalesce(`t`.`flag`,false) = 1)"},
		{"comparison with a non-boolean column", "select `t`.`id` AS `id`" + from + " where (coalesce(`t`.`flag`,false) = `t`.`a`)"},
		{"arithmetic after", "select (ifnull(`t`.`flag`,false) + 1) AS `v`" + from},
		{"arithmetic before", "select (1 + nullif(`t`.`flag`,false)) AS `v`" + from},
		{"aggregate", "select sum(coalesce(`t`.`flag`,false)) AS `v`" + from},
		{"another function", "select abs(coalesce(`t`.`flag`,false)) AS `v`" + from},
		{"concat", "select concat(coalesce(`t`.`flag`,false),_utf8mb4'x') AS `v`" + from},
		{"concat, later argument", "select concat(_utf8mb4'x',coalesce(`t`.`flag`,false)) AS `v`" + from},
		{"replace, later argument", "select replace(_utf8mb4'x',_utf8mb4'x',ifnull(`t`.`flag`,false)) AS `v`" + from},
		{"CASE with a number", "select (case when (`t`.`a` > 0) then coalesce(`t`.`flag`,false) else 1 end) AS `v`" + from},
		{"CASE with a number first", "select (case when (`t`.`a` > 0) then 0 else ifnull(`t`.`flag`,false) end) AS `v`" + from},
		{"UNION with a number", "select coalesce(`t`.`flag`,false) AS `v`" + from + " union select 1 AS `1`"},
		{"nested COALESCE as a number", "select (coalesce(coalesce(`t`.`flag`,false),false) = 1) AS `v`" + from},
		{"nested COALESCE with a number", "select coalesce(coalesce(`t`.`flag`,false),0) AS `v`" + from},
		{"IN a list of numbers", "select (coalesce(`t`.`flag`,false) in (1,2)) AS `v`" + from},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, env)
			if stmt != "" || reason == "" {
				t.Errorf("got stmt %q, reason %q, want a refusal", stmt, reason)
			}
		})
	}

	output := []struct{ name, body string }{
		{"compared with a boolean column", "select `t`.`id` AS `id`" + from + " where (coalesce(`t`.`flag`,false) = `t`.`ok`)"},
		{"compared with TRUE", "select `t`.`id` AS `id`" + from + " where (coalesce(`t`.`flag`,false) = true)"},
		{"CASE all boolean", "select (case when (`t`.`a` > 0) then coalesce(`t`.`flag`,false) else `t`.`ok` end) AS `v`" + from},
		{"UNION all boolean", "select coalesce(`t`.`flag`,false) AS `v`" + from + " union all select `t`.`ok` AS `ok`" + from},
		{"as a condition", "select `t`.`id` AS `id`" + from + " where coalesce(`t`.`flag`,false)"},
		{"CASE WHEN condition", "select (case when coalesce(`t`.`flag`,false) then 1 else 0 end) AS `v`" + from},
		{"COUNT of it", "select count(coalesce(`t`.`flag`,false)) AS `v`" + from},
	}
	for _, tc := range output {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, env)
			if reason != "" || stmt == "" {
				t.Errorf("not output: %s", reason)
			}
		})
	}
}

// A relaxed IN or BETWEEN predicate is boolean too: using its result as a
// number is refused (B-289).
func TestConvertPostgresViewBooleanPredicateUsedAsNumber(t *testing.T) {
	env := pgMixedEnv()
	const from = " from `t`"
	refused := []struct{ name, body, want string }{
		{"IN compared with a number", "select `t`.`id` AS `id`" + from + " where ((`t`.`flag` in (true,false)) = 1)", "the boolean expression IN"},
		{"IN compared with a non-boolean column", "select `t`.`id` AS `id`" + from + " where ((`t`.`flag` in (true,false)) = `t`.`a`)", "the boolean expression IN"},
		{"IN in arithmetic after", "select ((`t`.`flag` in (true,false)) + 1) AS `v`" + from, "the boolean expression IN"},
		{"IN in arithmetic before", "select (1 + (`t`.`flag` in (true,false))) AS `v`" + from, "the boolean expression IN"},
		{"IN as a function argument", "select sum((`t`.`flag` in (true,false))) AS `v`" + from, ""},
		{"IN in CASE with a number", "select (case when (`t`.`a` > 0) then (`t`.`flag` in (true,false)) else 1 end) AS `v`" + from, "the boolean expression IN"},
		{"IN in UNION with a number", "select (`t`.`flag` in (true,false)) AS `v`" + from + " union select 1 AS `1`", "the boolean expression IN"},
		{"NOT IN in arithmetic", "select ((`t`.`flag` not in (false,NULL)) + 1) AS `v`" + from, "the boolean expression IN"},
		{"BETWEEN compared with a number", "select `t`.`id` AS `id`" + from + " where ((`t`.`flag` between false and true) = 1)", "the boolean expression BETWEEN"},
		{"BETWEEN in arithmetic", "select ((`t`.`flag` between false and true) + 1) AS `v`" + from, "the boolean expression BETWEEN"},
		{"BETWEEN in CASE with a number", "select (case when (`t`.`a` > 0) then (`t`.`flag` between false and true) else 1 end) AS `v`" + from, "the boolean expression BETWEEN"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, env)
			if stmt != "" || reason == "" || tc.want != "" && !strings.Contains(reason, tc.want) ||
				!strings.Contains(reason, "PostgreSQL does not allow") {
				t.Errorf("got stmt %q, reason %q, want a refusal with %q", stmt, reason, tc.want)
			}
		})
	}

	output := []struct{ name, body string }{
		{"IN compared with a boolean column", "select `t`.`id` AS `id`" + from + " where ((`t`.`flag` in (true,false)) = `t`.`ok`)"},
		{"IN compared with TRUE", "select `t`.`id` AS `id`" + from + " where ((`t`.`flag` in (true,false)) = true)"},
		{"IN as a condition", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` in (true,false))"},
		{"IN CASE all boolean", "select (case when (`t`.`a` > 0) then (`t`.`flag` in (true,false)) else `t`.`ok` end) AS `v`" + from},
		{"IN UNION all boolean", "select (`t`.`flag` in (true,false)) AS `v`" + from + " union all select `t`.`ok` AS `ok`" + from},
		{"BETWEEN as a condition", "select `t`.`id` AS `id`" + from + " where (`t`.`flag` between false and true)"},
	}
	for _, tc := range output {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, env)
			if reason != "" || stmt == "" {
				t.Errorf("not output: %s", reason)
			}
		})
	}
}

// A relaxed IN or BETWEEN result in a view column or derived table is boolean
// too: using it as a number through them is refused (B-289).
func TestPostgresViewBooleanPredicateThroughViewAndDerived(t *testing.T) {
	for _, base := range []struct{ name, body string }{
		{"IN", "select (`t`.`flag` in (true,false)) AS `x` from `t`"},
		{"BETWEEN", "select (`t`.`flag` between false and true) AS `x` from `t`"},
	} {
		for _, tc := range []struct{ name, body string }{
			{"view, comparison", "select `z`.`x` AS `x` from `z` where (`z`.`x` = 1)"},
			{"view, arithmetic", "select (`z`.`x` + 1) AS `v` from `z`"},
			{"view, aggregate", "select sum(`z`.`x`) AS `v` from `z`"},
		} {
			t.Run(base.name+" "+tc.name, func(t *testing.T) {
				out, warnings := writePGViews([][2]string{{"a", tc.body}, {"z", base.body}}, map[string][]string{"a": {"z"}})
				if strings.Contains(out, `CREATE VIEW "a" AS`) || !strings.Contains(warnings, "view `a` is not output: the boolean column `x` of the view `z`") {
					t.Errorf("want a refusal\nout: %s\nwarnings: %s", out, warnings)
				}
			})
		}
		t.Run(base.name+" view, selected alone", func(t *testing.T) {
			out, warnings := writePGViews([][2]string{
				{"a", "select `z`.`x` AS `x` from `z`"},
				{"z", base.body},
			}, map[string][]string{"a": {"z"}})
			if !strings.Contains(out, `CREATE VIEW "a" AS`) {
				t.Errorf("not output: %s", warnings)
			}
		})
		derived := " from (" + base.body + ") `d`"
		for _, tc := range []struct{ name, body string }{
			{"derived, arithmetic", "select (`d`.`x` + 1) AS `v`" + derived},
			{"derived, comparison", "select `d`.`x` AS `x`" + derived + " where (`d`.`x` = 1)"},
			{"derived, aggregate", "select sum(`d`.`x`) AS `v`" + derived},
		} {
			t.Run(base.name+" "+tc.name, func(t *testing.T) {
				stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, pgMixedEnv())
				if stmt != "" || reason == "" {
					t.Errorf("got stmt %q, reason %q, want a refusal", stmt, reason)
				}
			})
		}
		t.Run(base.name+" derived, selected", func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS select `d`.`x` AS `x`"+derived, pgMixedEnv())
			if reason != "" || stmt == "" {
				t.Errorf("not output: %s", reason)
			}
		})
	}
}

// A relaxed COALESCE result in a view column or derived table is boolean too:
// using it as a number through them is refused (B-289).
func TestPostgresViewBooleanCallThroughViewAndDerived(t *testing.T) {
	const base = "select coalesce(`t`.`flag`,false) AS `x` from `t`"
	refused := []struct{ name, body string }{
		{"view, comparison", "select `z`.`x` AS `x` from `z` where (`z`.`x` = 1)"},
		{"view, arithmetic", "select (`z`.`x` + 1) AS `v` from `z`"},
		{"view, aggregate", "select sum(`z`.`x`) AS `v` from `z`"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			out, warnings := writePGViews([][2]string{{"a", tc.body}, {"z", base}}, map[string][]string{"a": {"z"}})
			if strings.Contains(out, `CREATE VIEW "a" AS`) || warnings == "" {
				t.Errorf("want a refusal\nout: %s\nwarnings: %s", out, warnings)
			}
		})
	}
	t.Run("view, passed on", func(t *testing.T) {
		out, warnings := writePGViews([][2]string{
			{"a", "select (`m`.`yes` + 1) AS `v` from `m`"},
			{"m", "select `z`.`x` AS `yes` from `z`"},
			{"z", base},
		}, map[string][]string{"a": {"m"}, "m": {"z"}})
		if strings.Contains(out, `CREATE VIEW "a" AS`) || warnings == "" {
			t.Errorf("want a refusal\nout: %s\nwarnings: %s", out, warnings)
		}
	})
	t.Run("view, selected alone", func(t *testing.T) {
		out, warnings := writePGViews([][2]string{
			{"a", "select `z`.`x` AS `x` from `z`"},
			{"z", base},
		}, map[string][]string{"a": {"z"}})
		if !strings.Contains(out, `CREATE VIEW "a" AS`) {
			t.Errorf("not output: %s", warnings)
		}
	})
	for _, tc := range []struct{ name, body string }{
		{"derived, arithmetic", "select (`d`.`x` + 1) AS `v` from (select coalesce(`t`.`flag`,false) AS `x` from `t`) `d`"},
		{"derived, comparison", "select `d`.`x` AS `x` from (select coalesce(`t`.`flag`,false) AS `x` from `t`) `d` where (`d`.`x` = 1)"},
		{"derived, aggregate", "select sum(`d`.`x`) AS `v` from (select coalesce(`t`.`flag`,false) AS `x` from `t`) `d`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS "+tc.body, pgMixedEnv())
			if stmt != "" || reason == "" {
				t.Errorf("got stmt %q, reason %q, want a refusal", stmt, reason)
			}
		})
	}
	t.Run("derived, selected", func(t *testing.T) {
		stmt, _, reason := convertPostgresView("v", "CREATE VIEW `v` AS select `d`.`x` AS `x` from (select coalesce(`t`.`flag`,false) AS `x` from `t`) `d`", pgMixedEnv())
		if reason != "" || stmt == "" {
			t.Errorf("not output: %s", reason)
		}
	})
	t.Run("derived from a view", func(t *testing.T) {
		out, warnings := writePGViews([][2]string{
			{"a", "select (`d`.`x` + 1) AS `v` from (select `z`.`x` AS `x` from `z`) `d`"},
			{"z", base},
		}, map[string][]string{"a": {"z"}})
		if strings.Contains(out, `CREATE VIEW "a" AS`) || warnings == "" {
			t.Errorf("want a refusal\nout: %s\nwarnings: %s", out, warnings)
		}
	})
}
