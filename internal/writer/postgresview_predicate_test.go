package writer

import "testing"

// The left side of a simple CASE, IN or BETWEEN is judged with each WHEN value,
// element or bound, one pair at a time (B-283).
func TestConvertPostgresViewPredicateBoolean(t *testing.T) {
	const from = " from `t`"
	sel := func(expr string) string { return "select " + expr + " AS `v`" + from }
	runPGMixedCases(t, "compared with", []pgMixedCase{
		{"case flag when 1", sel("(case `t`.`flag` when 1 then 2 end)"), viewRefused},
		{"case a when flag after a number", sel("(case `t`.`a` when 1 then 2 when `t`.`flag` then 4 end)"), viewRefused},
		{"case a when flag", sel("(case `t`.`a` when `t`.`flag` then 1 end)"), viewRefused},
		{"a in (flag,2)", sel("(`t`.`a` in (`t`.`flag`,2))"), viewRefused},
		{"1 in (flag,0)", sel("(1 in (`t`.`flag`,0))"), viewRefused},
		{"a between flag and 2", sel("(`t`.`a` between `t`.`flag` and 2)"), viewRefused},
		{"a between 0 and flag", sel("(`t`.`a` between 0 and `t`.`flag`)"), viewRefused},
		{"1 between 0 and flag", sel("(1 between 0 and `t`.`flag`)"), viewRefused},
		{"not in", sel("(`t`.`a` not in (2,`t`.`flag`))"), viewRefused},
		{"not between, lower", sel("(`t`.`a` not between `t`.`flag` and 2)"), viewRefused},
		{"not between, upper", sel("(`t`.`a` not between 0 and `t`.`flag`)"), viewRefused},
		{"negative left", sel("(-(1) in (`t`.`flag`))"), viewRefused},
		{"a text column on the left", sel("(`t`.`name` in (`t`.`flag`))"), viewRefused},
		{"in WHERE", "select `t`.`id` AS `v`" + from + " where ((`t`.`id` = 1) and (`t`.`a` in (`t`.`flag`,2)))", viewRefused},
		{"CASE as a lower bound without parentheses", sel("(`t`.`a` between case when ((`t`.`a` > 1) and (`t`.`a` < 3)) then 1 end and `t`.`flag`)"), viewRefused},
		{"nested simple CASE in a result", sel("(case `t`.`a` when 1 then (case `t`.`flag` when 1 then 2 end) end)"), viewRefused},
		{"WHEN after a nested CASE", sel("(case `t`.`a` when (case when (`t`.`a` > 1) then 1 else 2 end) then 1 when `t`.`flag` then 2 end)"), viewRefused},

		{"case flag when true", sel("(case `t`.`flag` when true then 1 end)"), viewOutput},
		{"case flag when null", sel("(case `t`.`flag` when NULL then 1 end)"), viewOutput},
		{"null in (flag,1)", sel("(NULL in (`t`.`flag`,1))"), viewOutput},
		{"true in (flag,false)", sel("(true in (`t`.`flag`,false))"), viewOutput},
		{"null between flag and 1", sel("(NULL between `t`.`flag` and 1)"), viewOutput},
		{"case flag when a boolean", sel("(case `t`.`flag` when `t`.`ok` then 1 end)"), viewOutput},
		{"true between booleans", sel("(true between `t`.`flag` and `t`.`ok`)"), viewOutput},
		{"integers only", sel("(`t`.`a` in (1,`t`.`id`))"), viewOutput},
		{"a column only in a subquery's ORDER BY", "select `u`.`id` AS `v` from `u` where `u`.`a` in (select `t`.`a` from `t` order by `t`.`a`,`t`.`flag`)", viewOutput},

		// Not judged, although PostgreSQL refuses them (design section 21.6).
		{"TRUE on the left is not judged with a number element", sel("(true in (`t`.`flag`,1))"), viewOutput},
		{"TRUE on the left is not judged with a number bound", sel("(true between `t`.`flag` and 1)"), viewOutput},
		{"a row", sel("((`t`.`a`,`t`.`flag`) in ((1,1)))"), viewOutput},
		{"case null when flag", sel("(case NULL when `t`.`flag` then 1 end)"), viewOutput},
		{"a subquery that selects a boolean", sel("(`t`.`a` in (select `t`.`flag` from `t`))"), viewOutput},

		{"columns inside a subquery", "select `u`.`id` AS `v` from `u` where `u`.`id` in (select `t`.`id` from `t` where (`t`.`a` in (`t`.`flag`,2)))", viewOutput},

		{"case function when flag", sel("(case abs(`t`.`a`) when `t`.`flag` then 1 end)"), viewCautioned},
		{"case flag when expression", sel("(case `t`.`flag` when (`t`.`a` > 1) then 1 end)"), viewCautioned},
		{"function in (flag,null)", sel("(abs(`t`.`a`) in (`t`.`flag`,NULL))"), viewCautioned},
		{"true in (flag,expression)", sel("(true in (`t`.`flag`,(`t`.`a` > 1)))"), viewOutput},
		{"function between flag and true", sel("(abs(`t`.`a`) between `t`.`flag` and true)"), viewCautioned},
		{"true between function and flag", sel("(true between abs(`t`.`a`) and `t`.`flag`)"), viewOutput},
		{"subquery on the left of a list with a boolean", sel("((select `u`.`a` from `u`) in (`t`.`flag`))"), viewCautioned},
	})
}
