package mask

import (
	"strings"
	"testing"
)

// exprUniqueCatalog has unique indexes that read columns through expressions and
// generated columns, not by naming them.
func exprUniqueCatalog() Catalog {
	str := func(name string) CatalogColumn {
		c := col(name, "VARCHAR", "varchar(60)", "varchar", "utf8mb4", true)
		c.Collation = "utf8mb4_bin"
		return c
	}
	gen := func(name, expr string) CatalogColumn {
		c := str(name)
		c.Generated, c.GenExpr = true, expr
		return c
	}
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "users",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			str("email"),
			str("one"),
			str("two"),
			str("pair"),
			str("plain"),
			str("free"),
			str("lit"),
			col("doc", "JSON", "json", "json", "", true),
			col("doc2", "JSON", "json", "json", "", true),
			gen("g_one", "lower(`one`)"),
			gen("g_two", "lower(`two`)"),
			gen("g_two2", "concat(`g_two`,'x')"),
			gen("g_doc2", "json_unquote(json_extract(`doc2`,'$.a'))"),
			gen("g_plain", "lower(`plain`)"),
			// Lexical matching can see a cycle here: it must end.
			gen("g_loop_a", "lower(`g_loop_b`)"),
			gen("g_loop_b", "concat(`g_loop_a`,`free`)"),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_email", Unique: true, Functional: true, Expressions: []string{"lower(`email`)"}},
			{Name: "uq_one", Unique: true, Columns: []string{"g_one"}},
			{Name: "uq_two", Unique: true, Columns: []string{"g_two2"}},
			{Name: "uq_pair", Unique: true, Columns: []string{"id"}, Functional: true, Expressions: []string{"(`id` + 1)", "upper(`pair`)"}},
			{Name: "uq_doc", Unique: true, Functional: true, Expressions: []string{"cast(json_unquote(json_extract(`doc`,'$.a')) as char(10))"}},
			{Name: "uq_doc2", Unique: true, Columns: []string{"g_doc2"}},
			{Name: "uq_lit", Unique: true, Functional: true, Expressions: []string{"concat(`id`,'lit')"}},
			{Name: "ix_plain", Columns: []string{"g_plain"}},
			{Name: "ix_plain_expr", Functional: true, Expressions: []string{"lower(`plain`)"}},
		},
	}}}}
}

func exprRule(column, body string) string {
	return "version: 1\nrules:\n  shop.users." + column + ":\n" + body
}

const (
	useShape = "    use: hash_keep_shape\n"
	useFixed = "    use: fixed\n    value: x\n"
)

// A transform that breaks keys is refused on a column a unique index reads
// through an expression or through generated columns: the dump cannot see the
// collision.
func TestUniqueThroughExpressionIsRefused(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	cases := []struct{ column, index string }{
		{"email", "uq_email"},
		{"one", "uq_one"},
		{"two", "uq_two"}, // two generated columns deep
		{"pair", "uq_pair"},
		{"free", ""},
	}
	for _, c := range cases {
		for _, use := range []string{useShape, useFixed} {
			_, err := resolveRules(t, exprUniqueCatalog(), exprRule(c.column, use), salt)
			if c.index == "" {
				if err != nil {
					t.Errorf("%s %q: %v, want none", c.column, use, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), `unique index "`+c.index+`"`) ||
				!strings.Contains(err.Error(), "expression or a generated column") {
				t.Errorf("%s %q: err = %v, want the unique index %q", c.column, use, err, c.index)
				continue
			}
			// Only fixed (and nullify) can be written with `checked: true`.
			if got, want := strings.Contains(err.Error(), "checked: true"), use == useFixed; got != want {
				t.Errorf("%s %q: err = %v, `checked: true` named = %v, want %v", c.column, use, err, got, want)
			}
		}
	}
}

func TestUniqueThroughExpressionAllows(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	cases := []struct{ name, rules string }{
		{"non-unique index", exprRule("plain", useShape)},
		{"name in a string literal only", exprRule("lit", useShape)},
		{"checked fixed", exprRule("email", useFixed+"    checked: true\n")},
		{"checked fixed, generated", exprRule("two", useFixed+"    checked: true\n")},
		{"nullify does not break keys", exprRule("email", "    use: nullify\n")},
		{"keep", exprRule("email", "    use: keep\n")},
		{"paths that keep", exprRule("doc", "    paths:\n      $.a:\n        use: keep\n")},
		{"paths that nullify", exprRule("doc", "    paths:\n      $.a:\n        use: nullify\n")},
	}
	for _, c := range cases {
		if _, err := resolveRules(t, exprUniqueCatalog(), c.rules, salt); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestUniqueThroughExpressionRefusesJSONPaths(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for column, index := range map[string]string{"doc": "uq_doc", "doc2": "uq_doc2"} {
		for _, use := range []string{"hash_keep_shape", "fixed\n        value: x"} {
			rules := exprRule(column, "    paths:\n      $.a:\n        use: "+use+"\n")
			_, err := resolveRules(t, exprUniqueCatalog(), rules, salt)
			if err == nil || !strings.Contains(err.Error(), `unique index "`+index+`"`) {
				t.Errorf("%s %q: err = %v, want the unique index %q", column, use, err, index)
				continue
			}
			// `checked` cannot be written with paths.
			if strings.Contains(err.Error(), "checked: true") {
				t.Errorf("%s %q: err = %v, names `checked: true`", column, use, err)
			}
		}
	}
}

// `checked: true` passes both the CHECK and the unique refusal, so the message
// must name both before the user writes it.
func TestUniqueThroughExpressionAndCheckAreBothReported(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	cat := exprUniqueCatalog()
	cat.Databases["shop"][0].Checks = []CatalogCheck{{Name: "ck_email", Clause: "(`email` like '%@%')"}}
	_, err := resolveRules(t, cat, exprRule("email", useFixed), salt)
	if err == nil || !strings.Contains(err.Error(), "ck_email") || !strings.Contains(err.Error(), `unique index "uq_email"`) {
		t.Errorf("err = %v, want both the CHECK constraint and the unique index", err)
	}
	// nullify does not break keys, so only the CHECK is reported.
	_, err = resolveRules(t, cat, exprRule("email", "    use: nullify\n"), salt)
	if err == nil || strings.Contains(err.Error(), "unique index") {
		t.Errorf("nullify: err = %v, want the CHECK constraint only", err)
	}
}
