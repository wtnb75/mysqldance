package writer

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
)

// A view that reads a table, a column or an alias over the limit is output with
// the shortened names, the ones CREATE TABLE has, and carries one caution that
// names every shortened name in the order of the tokens.
func TestPostgresViewOfLongNamesIsShortened(t *testing.T) {
	long := strings.Repeat("t", 64)
	longCol := strings.Repeat("c", 64)
	longAlias := strings.Repeat("a", 70)
	longView := strings.Repeat("v", 65)
	s := pgSchema()
	renameTable(&s, "parent", long)
	s.Views = []schemafile.View{{Name: longView, Create: viewHead + "select `" + long + "`.`" + longCol + "` AS `" + longAlias +
		"` from `" + long + "`"}}
	got, warns := writeSchemaText(t, s)
	q := func(n string) string { return `"` + pgShortName(n) + `"` }
	want := "CREATE VIEW " + q(longView) + " AS select " + q(long) + "." + q(longCol) + " AS " + q(longAlias) + " from " + q(long) + ";\n"
	if !strings.Contains(got, want) {
		t.Errorf("no shortened view, want %s in:\n%s", want, got)
	}
	if containsAny(warns, "over PostgreSQL's 63-byte limit") || containsAny(warns, "view `"+longView+"` is not output") {
		t.Errorf("the view was refused: %q", warns)
	}
	var cautions []string
	for _, w := range warns {
		if strings.Contains(w, "is output under shortened names") {
			cautions = append(cautions, w)
		}
	}
	if len(cautions) != 1 {
		t.Fatalf("want one notice, got %q", warns)
	}
	if containsAny(warns, "may differ from MySQL") {
		t.Errorf("shortening is reported as a difference of the result: %q", warns)
	}
	wantNames := "names over 63 bytes are shortened (`" + longView + "` to `" + pgShortName(longView) + "`, `" + long + "` to `" +
		pgShortName(long) + "`, `" + longCol + "` to `" + pgShortName(longCol) + "`, `" + longAlias + "` to `" + pgShortName(longAlias) + "`)"
	if !strings.Contains(cautions[0], wantNames) {
		t.Errorf("caution = %q, want it to hold %q", cautions[0], wantNames)
	}
}

// A name within the limit is not changed and gives no caution, and the output
// of a view is the same bytes as before names could be shortened.
func TestPostgresViewShortNamesUnchanged(t *testing.T) {
	_, caution, reason := convertPostgresView("v", viewHead+"select `child`.`id` AS `id` from `child`", pgViewEnv{})
	if reason != "" || len(caution) != 0 {
		t.Errorf("caution = %q, reason = %q", caution, reason)
	}
	name63 := strings.Repeat("n", 63)
	s := pgSchema()
	s.Views = []schemafile.View{{Name: name63, Create: viewHead + "select `child`.`id` AS `" + name63 + "` from `child`"}}
	got, warns := writeSchemaText(t, s)
	want := "CREATE VIEW \"" + name63 + "\" AS select \"child\".\"id\" AS \"" + name63 + "\" from \"child\";\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("want the file to end with %q, got:\n%s", want, got)
	}
	if containsAny(warns, "shortened") {
		t.Errorf("a 63-byte name gave a notice: %q", warns)
	}
}

// A view whose shortened name is the name of a table, or of another view that
// is output, is not output; the other one is.
func TestPostgresViewShortenedNameCollides(t *testing.T) {
	longView := strings.Repeat("v", 65)
	short := pgShortName(longView)

	s := pgSchema()
	renameTable(&s, "parent", short)
	s.Views = []schemafile.View{{Name: longView, Create: viewHead + "select 1 AS `a`"}}
	got, warns := writeSchemaText(t, s)
	if !containsAny(warns, "view `"+longView+"` is not output: its name is already used by") {
		t.Errorf("no refusal for the table name, warnings %q", warns)
	}
	if strings.Contains(got, "CREATE VIEW") {
		t.Errorf("the view is in the output:\n%s", got)
	}

	s = pgSchema()
	s.Views = []schemafile.View{
		{Name: short, Create: viewHead + "select 1 AS `a`"},
		{Name: longView, Create: viewHead + "select 2 AS `a`"},
	}
	got, warns = writeSchemaText(t, s)
	if n := strings.Count(got, "CREATE VIEW"); n != 1 {
		t.Errorf("%d views in the output, want 1:\n%s", n, got)
	}
	if !containsAny(warns, "its name is shortened to \""+short+"\", which the view `"+short+"` has") {
		t.Errorf("no refusal for the shortened name, warnings %q", warns)
	}
}

// A CHECK constraint still refuses a name over the limit (a view shortens it).
func TestPostgresIdentOverLimitRefused(t *testing.T) {
	long := strings.Repeat("c", 64)
	_, reason := pgDialect.ident("`" + long + "`")
	if !strings.Contains(reason, "over PostgreSQL's 63-byte limit") {
		t.Errorf("reason = %q", reason)
	}
	if got, reason := pgDialect.ident("`" + long[:63] + "`"); reason != "" || got != `"`+long[:63]+`"` {
		t.Errorf("63 bytes: got %q, reason %q", got, reason)
	}
}

func TestPostgresViews(t *testing.T) {
	views := []schemafile.View{
		{Name: "b_over", Create: viewHead + "select `v_a`.`a` AS `a` from `v_a`"},
		{Name: "a_bad", Create: viewHead + "select date_format(`child`.`created`,_utf8mb4'%Y') AS `y` from `child`"},
		{Name: "c_uses_bad", Create: viewHead + "select `a_bad`.`y` AS `y` from `a_bad`"},
		{Name: "d_foreign", Create: viewHead + "select `o`.`x`.`a` AS `a` from `o`.`x`", Reads: []string{"o"}},
		{Name: "e_flag", Create: viewHead + "select `child`.`id` AS `id` from `child` where (`child`.`note` = 1)"},
		{Name: "v_a", Create: viewHead + "select `child`.`id` AS `a` from `child` order by `child`.`id`"},
		{Name: "parent__uk_code", Create: viewHead + "select 1 AS `a`"},
	}
	deps := map[string][]string{"b_over": {"v_a"}, "c_uses_bad": {"a_bad"}}
	s := relationalSchema()
	s.Views = views
	s.ViewDeps = deps
	s.Defs["child"] = withBoolColumn(s.Defs["child"])

	got, warnings := writeSchemaText(t, s)
	if want := "CREATE VIEW \"v_a\" AS select \"child\".\"id\" AS \"a\" from \"child\" order by \"child\".\"id\";\n" +
		"CREATE VIEW \"b_over\" AS select \"v_a\".\"a\" AS \"a\" from \"v_a\";\n"; !strings.HasSuffix(got, want) {
		t.Errorf("views are not at the end in dependency order:\n%s", got)
	}
	for _, name := range []string{"a_bad", "c_uses_bad", "d_foreign", "e_flag", "parent__uk_code"} {
		if strings.Contains(got, "VIEW \""+name+"\"") {
			t.Errorf("view %s was not converted but is in the output:\n%s", name, got)
		}
	}
	for _, want := range []string{
		"view `a_bad` is not output: DATE_FORMAT() cannot be converted to PostgreSQL",
		"view `c_uses_bad` is not output: it reads the view `a_bad`, which is not output",
		"view `d_foreign` is not output: it reads another database (`o`)",
		"view `parent__uk_code` is not output: its name is already used by",
		"view `e_flag` is not output: the boolean column `note`",
		"view `v_a` is output, but its result may differ from MySQL: ORDER BY",
	} {
		if !containsAny(warnings, want) {
			t.Errorf("missing warning %q in %q", want, warnings)
		}
	}
	// The output and the warnings are the same on every run.
	again, warnings2 := writeSchemaText(t, s)
	if again != got || !reflect.DeepEqual(warnings, warnings2) {
		t.Error("two runs differ")
	}
}

// withBoolColumn makes the column note of the table a TINYINT(1).
func withBoolColumn(d source.TableDef) source.TableDef {
	d.Columns = slices.Clone(d.Columns)
	for i := range d.Columns {
		if d.Columns[i].Name == "note" {
			d.Columns[i].Type, d.Columns[i].DataType = "tinyint(1)", "tinyint"
		}
	}
	return d
}

func TestConvertPostgresView(t *testing.T) {
	env := pgViewEnv{
		Tables:   map[string]map[string]pgColumn{"t": {"flag": {Boolean: true}}},
		BoolCols: map[string]bool{"flag": true},
		PKs:      map[string][]string{"t": {"id"}, "two": {"a", "b"}},
		NotOut:   map[string]bool{"gen": true},
	}
	tests := []struct {
		name    string
		body    string
		want    string // the converted statement; "" when the view is not converted
		caution []string
		reason  string // a substring of the reason the view is not converted
	}{
		{name: "plain select requotes identifiers",
			body: "select `t`.`a` AS `a`,count(0) AS `n` from `t` where (`t`.`a` > 1)",
			want: "CREATE VIEW \"v\" AS select \"t\".\"a\" AS \"a\",count(0) AS \"n\" from \"t\" where (\"t\".\"a\" > 1);\n"},
		{name: "join",
			body: "select `a`.`id` AS `id` from (`a` join `b` on((`a`.`id` = `b`.`id`))) left join `c` on((`c`.`id` = `a`.`id`))",
			want: "CREATE VIEW \"v\" AS select \"a\".\"id\" AS \"id\" from (\"a\" join \"b\" on((\"a\".\"id\" = \"b\".\"id\"))) left join \"c\" on((\"c\".\"id\" = \"a\".\"id\"))" + ";\n"},
		{name: "quotes inside identifiers",
			body: "select `t`.`a``b` AS `x\"y` from `t`",
			want: "CREATE VIEW \"v\" AS select \"t\".\"a`b\" AS \"x\"\"y\" from \"t\";\n"},
		{name: "ifnull becomes coalesce",
			body: "select ifnull(`t`.`a`,0) AS `x` from `t`",
			want: "CREATE VIEW \"v\" AS select coalesce(\"t\".\"a\",0) AS \"x\" from \"t\";\n"},
		{name: "if becomes case",
			body:    "select if((`t`.`a` > 1),_utf8mb4'big',_utf8mb4'small') AS `s` from `t`",
			want:    "CREATE VIEW \"v\" AS select CASE WHEN (\"t\".\"a\" > 1) THEN 'big' ELSE 'small' END AS \"s\" from \"t\";\n",
			caution: []string{"a string literal"}},
		{name: "concat casts what is not a string literal",
			body:    "select concat(`t`.`a`,_utf8mb4' it\\'s') AS `c` from `t`",
			want:    "CREATE VIEW \"v\" AS select (CAST(\"t\".\"a\" AS text) || ' it''s') AS \"c\" from \"t\";\n",
			caution: []string{"a string literal"}},
		{name: "limit with an offset",
			body:    "select `t`.`a` AS `a` from `t` order by `t`.`a` limit 5,10",
			want:    "CREATE VIEW \"v\" AS select \"t\".\"a\" AS \"a\" from \"t\" order by \"t\".\"a\" limit 10 offset 5;\n",
			caution: []string{"ORDER BY"}},
		{name: "limit alone",
			body: "select `t`.`a` AS `a` from `t` limit 3",
			want: "CREATE VIEW \"v\" AS select \"t\".\"a\" AS \"a\" from \"t\" limit 3;\n"},
		{name: "division is cautioned",
			body:    "select (`t`.`a` / 2) AS `h` from `t`",
			want:    "CREATE VIEW \"v\" AS select (\"t\".\"a\" / 2) AS \"h\" from \"t\";\n",
			caution: []string{"a division"}},
		{name: "round has no double precision form",
			body:   "select round(`t`.`a`,2) AS `r` from `t`",
			reason: "ROUND()"},
		{name: "unknown function",
			body:   "select date_format(`t`.`d`,_utf8mb4'%Y') AS `y` from `t`",
			reason: "DATE_FORMAT"},
		{name: "check option",
			body:   "select `t`.`a` AS `a` from `t` WITH CASCADED CHECK OPTION",
			reason: "CHECK OPTION"},
		{name: "a string with a NUL byte",
			body:   "select 'a\\0b' AS `a` from `t`",
			reason: "NUL"},
		{name: "boolean column compared with a number",
			body:   "select `t`.`id` AS `id` from `t` where (`t`.`flag` = 1)",
			reason: "boolean"},
		{name: "number compared with a boolean column",
			body:   "select `t`.`id` AS `id` from `t` where (0 <> `t`.`flag`)",
			reason: "boolean"},
		{name: "boolean column in an aggregate",
			body:   "select sum(`t`.`flag`) AS `n` from `t`",
			reason: "boolean"},
		{name: "boolean column in arithmetic",
			body:   "select (`t`.`flag` + 1) AS `n` from `t`",
			reason: "boolean"},
		{name: "boolean column used as a condition and a value",
			body: "select `t`.`flag` AS `flag` from `t` where (`t`.`flag` and (`t`.`id` > 1))",
			want: "CREATE VIEW \"v\" AS select \"t\".\"flag\" AS \"flag\" from \"t\" where (\"t\".\"flag\" and (\"t\".\"id\" > 1));\n"},
		{name: "column that is not grouped",
			body:   "select `t`.`g` AS `g`,`t`.`x` AS `x` from `t` group by `t`.`g`",
			reason: "`t`.`x`"},
		{name: "grouped column and an aggregate",
			body:    "select `t`.`g` AS `g`,count(0) AS `n` from `t` group by `t`.`g`",
			want:    "CREATE VIEW \"v\" AS select \"t\".\"g\" AS \"g\",count(0) AS \"n\" from \"t\" group by \"t\".\"g\";\n",
			caution: []string{"GROUP BY"}},
		{name: "column that depends on a grouped primary key",
			body:    "select `t`.`id` AS `id`,`t`.`x` AS `x` from `t` group by `t`.`id`",
			want:    "CREATE VIEW \"v\" AS select \"t\".\"id\" AS \"id\",\"t\".\"x\" AS \"x\" from \"t\" group by \"t\".\"id\";\n",
			caution: []string{"GROUP BY"}},
		{name: "composite primary key grouped in part only",
			body:   "select `two`.`a` AS `a`,`two`.`x` AS `x` from `two` group by `two`.`a`",
			reason: "`two`.`x`"},
		{name: "a column that is not output",
			body:   "select `t`.`gen` AS `gen` from `t`",
			reason: "the column `gen`"},
		{name: "boolean column not in a list of numbers",
			body:   "select `t`.`id` AS `id` from `t` where (`t`.`flag` not in (0,1))",
			reason: "boolean"},
		{name: "limit count over what PostgreSQL holds",
			body:   "select `t`.`a` AS `a` from `t` limit 5,18446744073709551615",
			reason: "LIMIT"},
		{name: "a constant needs no grouping",
			body:    "select _utf8mb4'x' AS `kind`,`t`.`g` AS `g` from `t` group by `t`.`g`",
			want:    "CREATE VIEW \"v\" AS select 'x' AS \"kind\",\"t\".\"g\" AS \"g\" from \"t\" group by \"t\".\"g\";\n",
			caution: []string{"a string literal", "GROUP BY"}},
		{name: "boolean column in concat",
			body:   "select concat(`t`.`flag`,_utf8mb4'x') AS `c` from `t`",
			reason: "CONCAT()"},
		{name: "boolean column in coalesce",
			body:   "select coalesce(`t`.`flag`,0) AS `c` from `t`",
			reason: "COALESCE()"},
		{name: "boolean column in a list of numbers",
			body:   "select `t`.`id` AS `id` from `t` where (`t`.`flag` in (0,1))",
			reason: "boolean"},
		{name: "an alias does not take the primary key of the table of its name",
			body:   "select `t`.`id` AS `id`,`t`.`x` AS `x` from `u` `t` group by `t`.`id`",
			reason: "`t`.`x`"},
		{name: "a subquery in the select list is not checked",
			body:    "select `t`.`g` AS `g`,(select `u`.`a` from `u` limit 1) AS `m` from `t` group by `t`.`g`",
			want:    "CREATE VIEW \"v\" AS select \"t\".\"g\" AS \"g\",(select \"u\".\"a\" from \"u\" limit 1) AS \"m\" from \"t\" group by \"t\".\"g\";\n",
			caution: []string{"GROUP BY"}},
		{name: "union branches are checked one by one",
			body:   "select `t`.`g` AS `g` from `t` union select `t`.`g` AS `g`,`t`.`x` AS `x` from `t` group by `t`.`g`",
			reason: "`t`.`x`"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, caution, reason := convertPostgresView("v", viewHead+tc.body, env)
			if tc.reason != "" {
				if reason == "" {
					t.Fatalf("converted to %q, want a refusal containing %q", got, tc.reason)
				}
				if !strings.Contains(reason, tc.reason) {
					t.Fatalf("reason = %q, want it to contain %q", reason, tc.reason)
				}
				if got != "" {
					t.Errorf("statement = %q with a refusal, want none", got)
				}
				return
			}
			if reason != "" {
				t.Fatalf("refused: %s", reason)
			}
			if got != tc.want {
				t.Errorf("statement =\n%s\nwant\n%s", got, tc.want)
			}
			if !reflect.DeepEqual(caution, tc.caution) {
				t.Errorf("caution = %q, want %q", caution, tc.caution)
			}
		})
	}
}

func TestNewPGViewEnv(t *testing.T) {
	defs := map[string]source.TableDef{
		"t": {
			Columns: []source.ColumnDef{
				{Name: "id", Type: "int", DataType: "int"},
				{Name: "flag", Type: "tinyint(1)", DataType: "tinyint"},
				{Name: "small", Type: "tinyint(1) unsigned", DataType: "tinyint"},
				{Name: "g", Type: "int", DataType: "int", Generated: true},
			},
			Indexes: []source.IndexDef{
				{Name: "PRIMARY", Parts: []source.IndexPart{{Column: "id"}}},
				{Name: "u", Unique: true, Parts: []source.IndexPart{{Column: "flag"}}},
			},
		},
	}
	env := newPGViewEnv(defs)
	if !reflect.DeepEqual(env.BoolCols, map[string]bool{"flag": true}) {
		t.Errorf("BoolCols = %v, want only flag", env.BoolCols)
	}
	if !reflect.DeepEqual(env.NotOut, map[string]bool{"g": true}) {
		t.Errorf("NotOut = %v, want only g", env.NotOut)
	}
	if !reflect.DeepEqual(env.PKs, map[string][]string{"t": {"id"}}) {
		t.Errorf("PKs = %v, want t: id", env.PKs)
	}
}

// The ORDER BY of a grouped query and the aliases of HAVING (design section
// 21.3: o1 and h7 are refused, h2-h4 and o2-o5 are output).
func TestConvertPostgresViewOrderByAndHaving(t *testing.T) {
	env := pgViewEnv{PKs: map[string][]string{"t": {"id"}, "two": {"a", "b"}}}
	const notGrouped, byAlias = "without grouping it", "in HAVING"
	const from = "select `t`.`a` AS `a`,count(0) AS `n` from `t` group by `t`.`a` "
	const agg = "select count(0) AS `n` from `t` "
	const inHaving, inOrder, inExpr = "in HAVING without GROUP BY", "in an aggregate query without GROUP BY", "in an ORDER BY expression"
	const byID = "select `t`.`id` AS `id` from `t` group by `t`.`id` "
	tests := []struct {
		name   string
		body   string
		reason string // "" when the view is converted
	}{
		{name: "o1 column that is not grouped", body: from + "order by `t`.`b`", reason: notGrouped},
		{name: "o1 descending", body: from + "order by `t`.`b` desc", reason: notGrouped},
		{name: "o1 ascending, second item", body: from + "order by `t`.`a` desc,`t`.`b` asc limit 1", reason: notGrouped},
		{name: "expression of a column that is not grouped", body: from + "order by (`t`.`b` + 1)", reason: notGrouped},
		{name: "column beside an aggregate", body: from + "order by (sum(`t`.`b`) + `t`.`b`) desc", reason: notGrouped},
		{name: "plain column with an expression in GROUP BY",
			body:   "select count(0) AS `n` from `t` group by (`t`.`a` + 1) order by `t`.`b`",
			reason: notGrouped},
		{name: "composite primary key grouped in part only",
			body:   "select `two`.`a` AS `a` from `two` group by `two`.`a` order by `two`.`x`",
			reason: notGrouped},
		{name: "primary key grouped under another alias",
			body:   "select `x`.`id` AS `id` from (`t` `x` join `t` `y`) group by `x`.`id` order by `y`.`a`",
			reason: notGrouped},
		{name: "derived table has no primary key",
			body:   "select `t`.`id` AS `id` from (select `u`.`id` AS `id`,`u`.`b` AS `b` from `u`) `t` group by `t`.`id` order by `t`.`b`",
			reason: notGrouped},
		{name: "expression of grouped columns", body: from + "order by (`t`.`a` + 1) desc"},
		{name: "expression in GROUP BY, ordered by the same expression",
			body: "select count(0) AS `n` from `t` group by upper(`t`.`a`) order by upper(`t`.`a`) desc"},
		{name: "expression in ORDER BY is not looked into with an expression in GROUP BY",
			body: "select count(0) AS `n` from `t` group by (`t`.`a` + 1) order by ((`t`.`a` + 1) * 2)"},
		{name: "o2 grouped column", body: from + "order by `t`.`a` desc"},
		{name: "o3 column of a grouped primary key", body: byID + "order by `t`.`b`"},
		{name: "o3 composite primary key",
			body: "select `two`.`a` AS `a` from `two` group by `two`.`a`,`two`.`b` order by `two`.`x`"},
		{name: "o3 primary key of an aliased table",
			body: "select `x`.`id` AS `id` from `t` `x` group by `x`.`id` order by `x`.`b` desc"},
		{name: "o4 aggregate", body: from + "order by sum(`t`.`b`) desc"},
		{name: "o4 aggregate in an expression", body: from + "order by (max(`t`.`b`) + 1)"},
		{name: "o5 alias of an aggregate", body: from + "order by `n` desc"},
		{name: "subquery in ORDER BY", body: from + "order by (select max(`u`.`b`) from `u`)"},
		{name: "ORDER BY of a UNION",
			body: "select `t`.`a` AS `a` from `t` group by `t`.`a` union select `t`.`a` AS `a` from `t` group by `t`.`a` order by `a`"},
		{name: "h7 HAVING reads an alias", body: from + "having (`n` > 1)", reason: byAlias},
		{name: "h7 alias deep in parentheses", body: from + "having ((`t`.`a` > 0) and (abs((`n` - 1)) > 1))", reason: byAlias},
		{name: "h7 without GROUP BY", body: "select count(0) AS `n` from `t` having (`n` > 0)", reason: byAlias},
		{name: "h7 alias before ORDER BY", body: from + "having (`n` > 1) order by `t`.`a`", reason: byAlias},
		{name: "h7 alias beside a subquery", body: from + "having ((select 1) < `n`)", reason: byAlias},
		{name: "h7 in the first branch of a UNION",
			body:   "select count(0) AS `n` from `t` having (`n` > 0) union select 1 AS `n`",
			reason: byAlias},
		{name: "h2 HAVING reads a grouped column", body: from + "having (`t`.`a` > 1) order by `t`.`a`"},
		{name: "h3 HAVING reads a column of a grouped primary key",
			body: "select `t`.`id` AS `id`,`t`.`b` AS `b` from `t` group by `t`.`id` having (`t`.`b` > 1)"},
		{name: "h4 HAVING reads an aggregate", body: from + "having (count(0) > 1)"},
		{name: "identifiers in a subquery of HAVING",
			body: from + "having `t`.`a` in (select `id` AS `id` from `u` where exists(select 1 from `u` where (`b` = 1)))"},

		// Without GROUP BY, nothing is grouped.
		{name: "HAVING reads a column without GROUP BY", body: "select `t`.`a` AS `a` from `t` having (`t`.`a` > 1)", reason: inHaving},
		{name: "HAVING reads a column beside an aggregate",
			body:   "select count(0) AS `n` from `t` having ((count(0) > 0) and (`t`.`a` > 1))",
			reason: inHaving},
		{name: "HAVING without GROUP BY has no primary key exemption",
			body: "select `t`.`id` AS `id` from `t` having (`t`.`id` > 1)", reason: inHaving},
		{name: "HAVING without GROUP BY in a UNION",
			body:   "select 1 AS `n` union all select `t`.`a` AS `a` from `t` having (`t`.`a` > 1)",
			reason: inHaving},
		{name: "HAVING of an aggregate without GROUP BY", body: "select count(0) AS `n` from `t` having (count(`t`.`a`) > 0)"},
		{name: "HAVING of a constant without GROUP BY", body: "select count(0) AS `n` from `t` having (1 = 1)"},
		{name: "ORDER BY a column of an aggregate query", body: agg + "order by `t`.`b`", reason: inOrder},
		{name: "ORDER BY the primary key of an aggregate query", body: agg + "order by `t`.`id` desc", reason: inOrder},
		{name: "ORDER BY an expression of a column of an aggregate query", body: agg + "order by (`t`.`b` + 1)", reason: inOrder},
		{name: "ORDER BY a column when only ORDER BY aggregates",
			body: "select 1 AS `n` from `t` order by count(0),`t`.`b`", reason: inOrder},
		{name: "ORDER BY a column when only HAVING aggregates",
			body: "select 1 AS `n` from `t` having (count(0) > 0) order by `t`.`b`", reason: inOrder},
		{name: "ORDER BY in an aggregate reads a column", body: agg + "order by max(`t`.`b`)"},
		{name: "ORDER BY of a query that is not an aggregate one", body: "select `t`.`a` AS `a` from `t` order by `t`.`b`"},
		{name: "an aggregate in a subquery does not make the query an aggregate one",
			body: "select (select count(0) from `u`) AS `n` from `t` order by `t`.`b`"},
		{name: "ORDER BY a subquery in an aggregate query", body: agg + "order by (select max(`u`.`b`) from `u`)"},

		// An alias is known to PostgreSQL only as a whole ORDER BY item.
		{name: "alias in an expression", body: "select `t`.`a` AS `n` from `t` order by (`n` + 1)", reason: inExpr},
		{name: "alias in an expression of a grouped query", body: from + "order by (`n` + 1) desc", reason: inExpr},
		{name: "alias in an expression with an expression in GROUP BY",
			body:   "select count(0) AS `n` from `t` group by (`t`.`a` + 1) order by (`n` + 1)",
			reason: inExpr},
		{name: "alias in the argument of an aggregate", body: from + "order by sum(`n`)", reason: inExpr},
		{name: "alias in the argument of a function", body: "select `t`.`a` AS `n` from `t` order by abs(`n`)", reason: inExpr},
		{name: "alias in an expression, second item", body: from + "order by `n`,(`a` + 1)", reason: inExpr},
		{name: "alias in an expression of a UNION",
			body:   "select `t`.`a` AS `a` from `t` union select `t`.`b` AS `b` from `t` order by (`a` + 1)",
			reason: inExpr},
		{name: "alias in an expression after a UNION in parentheses",
			body:   "(select `t`.`a` AS `a` from `t`) union (select `t`.`b` AS `b` from `t`) order by (`a` + 1)",
			reason: inExpr},
		{name: "alias in an expression in a SELECT of a UNION in parentheses",
			body:   "select 1 AS `n` union all (select `t`.`a` AS `a` from `t` order by (`a` + 1) limit 1)",
			reason: inExpr},
		{name: "alias alone", body: "select `t`.`a` AS `n` from `t` order by `n`"},
		{name: "alias alone, descending", body: "select `t`.`a` AS `n` from `t` order by `n` desc"},
		{name: "alias alone in parentheses", body: "select `t`.`a` AS `n` from `t` order by (`n`) desc"},
		{name: "names in a subquery of ORDER BY", body: from + "order by (select max(`b`) from `u`)"},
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

// Every SELECT of a UNION is checked, also behind ALL and in parentheses.
func TestConvertPostgresViewUnionBranches(t *testing.T) {
	env := pgViewEnv{PKs: map[string][]string{"t": {"id"}}}
	const notGrouped, byAlias = "without grouping it", "in HAVING"
	const good = "select `t`.`a` AS `a` from `t`"
	const bad = "select `t`.`b` AS `a` from `t` group by `t`.`a`"
	const alias = "select `t`.`a` AS `z` from `t` group by `t`.`a` having (`z` > 1)"
	const byID = "select `t`.`a` AS `a` from `t` group by `t`.`id`"
	const aliasedByID = "select `x`.`a` AS `a` from `t` `x` group by `x`.`id`"
	tests := []struct {
		name   string
		body   string
		reason string // "" when the view is converted
	}{
		{name: "second branch of UNION ALL", body: good + " union all " + bad, reason: notGrouped},
		{name: "third branch of UNION ALL", body: good + " union all " + good + " union all " + bad, reason: notGrouped},
		{name: "HAVING alias after UNION ALL", body: good + " union all " + alias, reason: byAlias},
		{name: "first branch in parentheses", body: "(" + bad + ") union " + good, reason: notGrouped},
		{name: "later branch in parentheses", body: good + " union (" + bad + ")", reason: notGrouped},
		{name: "later branch in parentheses after ALL", body: good + " union all (" + bad + " limit 1)", reason: notGrouped},
		{name: "HAVING alias in the first branch in parentheses", body: "(" + alias + ") union all (" + good + ")", reason: byAlias},
		{name: "HAVING alias in a later branch in parentheses", body: good + " union (" + alias + ")", reason: byAlias},
		{name: "doubled parentheses", body: good + " union ((" + bad + "))", reason: notGrouped},
		{name: "nested UNION in parentheses", body: "(" + good + " union all (" + bad + ")) union " + good, reason: notGrouped},
		{name: "ORDER BY and LIMIT after a branch in parentheses",
			body: "(" + good + ") union (" + bad + ") order by `a` limit 1", reason: notGrouped},
		{name: "primary key in UNION", body: byID + " union " + byID},
		{name: "primary key in UNION ALL", body: byID + " union all " + byID},
		{name: "primary key in branches in parentheses", body: "(" + byID + ") union all (" + byID + " limit 1)"},
		{name: "ORDER BY of a UNION ALL", body: byID + " union all " + byID + " order by `a`"},
		{name: "ORDER BY behind UNION ALL", body: good + " union all " + good + " group by `t`.`a` order by `t`.`b`", reason: notGrouped},
		{name: "ORDER BY in parentheses", body: good + " union (" + good + " group by `t`.`a` order by `t`.`b` limit 1)", reason: notGrouped},
		{name: "primary key of an aliased table after UNION ALL", body: good + " union all " + aliasedByID},
		{name: "primary key of an aliased table in parentheses", body: good + " union all (" + aliasedByID + " limit 1)"},
		{name: "alias of another table's name", body: good + " union all select `u`.`a` AS `a` from `t` `u` group by `u`.`id`"},
		{name: "aliased table grouped by another column",
			body: good + " union all select `x`.`a` AS `a` from `t` `x` group by `x`.`b`", reason: notGrouped},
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

// An expression of the SELECT list is grouped when every column it reads is
// (design section 21.3: e1, e2, e4, e6 and e8 are output, e5, a6, a7 and a9
// are refused).
func TestConvertPostgresViewGroupedExpression(t *testing.T) {
	env := pgViewEnv{PKs: map[string][]string{"t": {"id"}, "u": {"id"}, "two": {"a", "b"}}}
	tests := []struct {
		name   string
		body   string
		reason string // "" when the view is converted
	}{
		{name: "e1 function", body: "select upper(`t`.`name`) AS `x` from `t` group by `t`.`name`"},
		{name: "e2 arithmetic", body: "select (`t`.`a` + 1) AS `x` from `t` group by `t`.`a`"},
		{name: "e3 the GROUP BY expression", body: "select upper(`t`.`name`) AS `x` from `t` group by upper(`t`.`name`)"},
		{name: "e4 coalesce", body: "select coalesce(`t`.`a`,0) AS `x` from `t` group by `t`.`a`"},
		{name: "e6 case", body: "select (case when (`t`.`a` > 1) then 1 else 0 end) AS `x` from `t` group by `t`.`a`"},
		{name: "e7 the GROUP BY expression in parentheses", body: "select (`t`.`a` + 1) AS `x` from `t` group by (`t`.`a` + 1)"},
		{name: "e8 later branch of a UNION",
			body: "select `t`.`a` AS `x` from `t` group by `t`.`a` union select (`u`.`a` + 1) AS `x` from `u` group by `u`.`a`"},
		{name: "two grouped columns", body: "select (`t`.`a` + `t`.`b`) AS `x` from `t` group by `t`.`a`,`t`.`b`"},
		{name: "columns of a grouped primary key", body: "select (`t`.`a` + `t`.`b`) AS `x` from `t` group by `t`.`id`"},
		{name: "columns of an aliased grouped primary key",
			body: "select (`x`.`a` + 1) AS `x` from `t` `x` group by `x`.`id`"},
		{name: "grouped column beside a column of a grouped primary key",
			body: "select (`t`.`id` + `u`.`a`) AS `x` from (`t` join `u`) group by `t`.`id`,`u`.`a`"},
		{name: "grouped column beside an expression in GROUP BY",
			body: "select (`t`.`a` + 1) AS `x` from `t` group by `t`.`a`,upper(`t`.`name`)"},
		{name: "primary key beside a derived UNION with branches in parentheses",
			body: "select `t`.`a` AS `x` from (`t` join ((select `u`.`id` AS `id` from `u` limit 1) union (select `u`.`id` AS `id` from `u`)) `d`) group by `t`.`id`"},

		{name: "e5 column that is not grouped", body: "select (`t`.`b` + 1) AS `x` from `t` group by `t`.`a`",
			reason: "it selects `t`.`b` without grouping it"},
		{name: "one of two columns grouped", body: "select (`t`.`a` + `t`.`b`) AS `x` from `t` group by `t`.`a`",
			reason: "it selects `t`.`b` without grouping it"},
		{name: "a6 part of a primary key", body: "select `two`.`x` AS `x` from `two` group by `two`.`a`",
			reason: "`two`.`x`"},
		{name: "a6 in an expression", body: "select (`two`.`x` + 1) AS `x` from `two` group by `two`.`a`",
			reason: "`two`.`x`"},
		{name: "a7 unique column only", body: "select `uq`.`x` AS `x` from `uq` group by `uq`.`id`",
			reason: "`uq`.`x`"},
		{name: "a7 in an expression", body: "select (`uq`.`x` + 1) AS `x` from `uq` group by `uq`.`id`",
			reason: "`uq`.`x`"},
		{name: "a9 primary key of the other table",
			body:   "select `u`.`a` AS `x` from (`t` join `u`) group by `t`.`id`",
			reason: "`u`.`a`"},
		{name: "a9 in an expression",
			body:   "select (`t`.`a` + `u`.`a`) AS `x` from (`t` join `u`) group by `t`.`id`",
			reason: "`u`.`a`"},
		{name: "column under a GROUP BY expression of it",
			body:   "select `t`.`name` AS `x` from `t` group by upper(`t`.`name`)",
			reason: "`t`.`name`"},
		{name: "expression of a column under a GROUP BY expression of it",
			body:   "select lower(`t`.`name`) AS `x` from `t` group by upper(`t`.`name`)",
			reason: "`t`.`name`"},
		{name: "column beside the GROUP BY expression",
			body:   "select concat(upper(`t`.`name`),`t`.`name`) AS `x` from `t` group by upper(`t`.`name`)",
			reason: "`t`.`name`"},
		{name: "derived table of the name of a table has no primary key",
			body:   "select (`t`.`b` + 1) AS `x` from (select `u`.`id` AS `id`,`u`.`b` AS `b` from `u`) `t` group by `t`.`id`",
			reason: "`t`.`b`"},
		{name: "column of a derived table of the name of a table",
			body:   "select `t`.`b` AS `x` from (select `u`.`id` AS `id`,`u`.`b` AS `b` from `u`) `t` group by `t`.`id`",
			reason: "`t`.`b`"},
		{name: "name without a table", body: "select (`b` + 1) AS `x` from `t` group by `t`.`a`",
			reason: "without grouping it"},
		{name: "name without a table beside a grouped column",
			body:   "select (`t`.`a` + `b`) AS `x` from `t` group by `t`.`a`",
			reason: "without grouping it"},
		{name: "WITH ROLLUP", body: "select (`t`.`a` + 1) AS `x` from `t` group by `t`.`a`,`t`.`b` with rollup",
			reason: "WITH cannot be converted"},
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
