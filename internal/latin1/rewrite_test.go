package latin1

import (
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

func ccol(name, typ, collation string) mask.CatalogColumn {
	return mask.CatalogColumn{Name: name, ColumnType: typ, CharacterSet: "latin1", Collation: collation}
}

//go:fix inline
func TestTargetCollation(t *testing.T) {
	for from, want := range map[string]string{
		"latin1_swedish_ci": "utf8mb4_general_ci",
		"latin1_general_ci": "utf8mb4_general_ci",
		"latin1_bin":        "utf8mb4_bin",
		"LATIN1_BIN":        "utf8mb4_bin",
	} {
		got, err := TargetCollation(from)
		if err != nil || got != want {
			t.Errorf("TargetCollation(%q) = %q, %v; want %q", from, got, err, want)
		}
	}
	for _, from := range []string{"latin1_german1_ci", "latin1_spanish_ci", "latin1_danish_ci", "", "utf8mb4_bin"} {
		if got, err := TargetCollation(from); err == nil {
			t.Errorf("TargetCollation(%q) = %q, want an error", from, got)
		}
	}
}

func rewriteCatalog() mask.Catalog {
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{"d": {
		{Name: "t", Columns: []mask.CatalogColumn{
			{Name: "id", ColumnType: "int"},
			ccol("a", "varchar(10)", "latin1_swedish_ci"),
			ccol("b", "char(3)", "latin1_bin"),
			ccol("c", "text", "latin1_general_ci"),
		}},
	}}}
}

func TestCheckRewriteBuildsTheColumns(t *testing.T) {
	cols := []Column{{DB: "d", Table: "t", Column: "a"}, {DB: "d", Table: "t", Column: "b"}, {DB: "d", Table: "t", Column: "c"}}
	got, err := CheckRewrite(cols, rewriteCatalog(), nil)
	if err != nil {
		t.Fatalf("CheckRewrite: %v", err)
	}
	want := []Rewrite{
		{Column: cols[0], Type: "varchar(10)", From: "latin1_swedish_ci", To: "utf8mb4_general_ci"},
		{Column: cols[1], Type: "char(3)", From: "latin1_bin", To: "utf8mb4_bin"},
		{Column: cols[2], Type: "text", From: "latin1_general_ci", To: "utf8mb4_general_ci"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("rewrite %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCheckRewriteRefusesAnUnmappedCollation(t *testing.T) {
	cat := rewriteCatalog()
	cat.Databases["d"][0].Columns[1].Collation = "latin1_german1_ci"
	_, err := CheckRewrite([]Column{{DB: "d", Table: "t", Column: "a"}}, cat, nil)
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range []string{"d.t.a", "latin1_german1_ci"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not mention %q", err, s)
		}
	}
}

func TestCheckRewriteRefusesNonASCII(t *testing.T) {
	cases := map[string]struct {
		typ string
		ex  Extra
	}{
		"default": {"varchar(10)", Extra{Default: new("café")}},
		"comment": {"varchar(10)", Extra{Comment: "über"}},
		"enum":    {"enum('a','ä')", Extra{}},
		"set":     {"set('a','ä')", Extra{}},
	}
	for name, c := range cases {
		cat := rewriteCatalog()
		cat.Databases["d"][0].Columns[1].ColumnType = c.typ
		col := Column{DB: "d", Table: "t", Column: "a"}
		_, err := CheckRewrite([]Column{col}, cat, Details{col: c.ex})
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if !strings.Contains(err.Error(), "d.t.a") {
			t.Errorf("%s: error %q does not name the column", name, err)
		}
		// The value itself stays out of the message.
		for _, bad := range []string{"café", "über", "ä"} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("%s: error %q contains the value", name, err)
			}
		}
	}
	// ASCII everywhere is fine, and a column that is not rewritten is not looked at.
	col := Column{DB: "d", Table: "t", Column: "a"}
	other := Column{DB: "d", Table: "t", Column: "b"}
	_, err := CheckRewrite([]Column{col}, rewriteCatalog(), Details{
		col: {Default: new("x"), Comment: "plain"}, other: {Comment: "über"},
	})
	if err != nil {
		t.Errorf("ASCII: %v", err)
	}
}

func TestCheckRewriteRefusesAGeneratedColumnThatReadsARewrittenOne(t *testing.T) {
	gen := func(name, charset string) mask.CatalogColumn {
		return mask.CatalogColumn{Name: name, CharacterSet: charset, Collation: charset + "_bin", Generated: true, ColumnType: "varchar(10)"}
	}
	build := func(g1, g2 mask.CatalogColumn) mask.Catalog {
		cat := rewriteCatalog()
		cat.Databases["d"][0].Columns = append(cat.Databases["d"][0].Columns, g1, g2)
		return cat
	}
	a := Column{DB: "d", Table: "t", Column: "a"}
	d := func(c string) Column { return Column{DB: "d", Table: "t", Column: c} }

	// Directly: a latin1 generated column reads a.
	cat := build(gen("g", "latin1"), gen("h", "utf8mb4"))
	_, err := CheckRewrite([]Column{a}, cat, Details{d("g"): {GenExpr: "concat(`a`,'x')"}, d("h"): {GenExpr: "upper(`id`)"}})
	if err == nil || !strings.Contains(err.Error(), "d.t.g") {
		t.Errorf("direct: err = %v, want one naming d.t.g", err)
	}
	// Through another generated column: h (utf8mb4) reads a, g (latin1) reads h.
	_, err = CheckRewrite([]Column{a}, cat, Details{d("h"): {GenExpr: "upper(`A`)"}, d("g"): {GenExpr: "concat(`h`,'x')"}})
	if err == nil || !strings.Contains(err.Error(), "d.t.g") {
		t.Errorf("indirect: err = %v, want one naming d.t.g", err)
	}
	// A generated column that does not read it, or one that is not latin1, passes.
	_, err = CheckRewrite([]Column{a}, cat, Details{d("g"): {GenExpr: "concat(`id`,'x')"}, d("h"): {GenExpr: "upper(`a`)"}})
	if err != nil {
		t.Errorf("unrelated: %v", err)
	}
}

func fkCatalog() mask.Catalog {
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{
		"d": {
			{Name: "parent", Columns: []mask.CatalogColumn{ccol("code", "varchar(10)", "latin1_bin")}},
			{Name: "child", Columns: []mask.CatalogColumn{ccol("code", "varchar(10)", "latin1_bin")},
				ForeignKeys: []mask.CatalogFK{{Name: "fk_c", Columns: []string{"code"}, RefDB: "d", RefTable: "parent", RefColumns: []string{"code"}}}},
		},
		"e": {
			{Name: "far", Columns: []mask.CatalogColumn{ccol("code", "varchar(10)", "latin1_bin")},
				ForeignKeys: []mask.CatalogFK{{Name: "fk_far", Columns: []string{"code"}, RefDB: "other", RefTable: "p", RefColumns: []string{"code"}}}},
		},
	}}
}

func TestCheckRewriteForeignKeys(t *testing.T) {
	p := Column{DB: "d", Table: "parent", Column: "code"}
	c := Column{DB: "d", Table: "child", Column: "code"}
	if _, err := CheckRewrite([]Column{p, c}, fkCatalog(), nil); err != nil {
		t.Errorf("both sides: %v", err)
	}
	for name, cols := range map[string][]Column{"child only": {c}, "parent only": {p}} {
		_, err := CheckRewrite(cols, fkCatalog(), nil)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		for _, s := range []string{"fk_c", "child", "parent", "code"} {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("%s: error %q does not mention %q", name, err, s)
			}
		}
	}
	// A parent in a database that is not dumped.
	far := Column{DB: "e", Table: "far", Column: "code"}
	if _, err := CheckRewrite([]Column{far}, fkCatalog(), nil); err == nil || !strings.Contains(err.Error(), "fk_far") {
		t.Errorf("parent outside the dump: err = %v", err)
	}
}

func TestCheckRewriteForeignKeyToATableThatIsNotOutput(t *testing.T) {
	c := Column{DB: "d", Table: "child", Column: "code"}
	// An excluded parent: its columns are never rewritten.
	cat := fkCatalog()
	cat.Databases["d"][0].Excluded = true
	if _, err := CheckRewrite([]Column{c}, cat, nil); err == nil {
		t.Error("excluded parent: no error")
	}
	// A --no-data parent is output (its schema is), but its columns cannot be named.
	cat = fkCatalog()
	cat.Databases["d"][0].NoData = true
	if _, err := CheckRewrite([]Column{c}, cat, nil); err == nil {
		t.Error("no-data parent: no error")
	}
	// An excluded child is not output, so its foreign key does not count.
	cat = fkCatalog()
	cat.Databases["d"][1].Excluded = true
	p := Column{DB: "d", Table: "parent", Column: "code"}
	if _, err := CheckRewrite([]Column{p}, cat, nil); err != nil {
		t.Errorf("excluded child: %v", err)
	}
}

func TestCheckRewriteReportsEveryProblem(t *testing.T) {
	cat := rewriteCatalog()
	cat.Databases["d"][0].Columns[1].Collation = "latin1_german1_ci"
	cat.Databases["d"][0].Columns[2].Collation = "latin1_danish_ci"
	_, err := CheckRewrite([]Column{{DB: "d", Table: "t", Column: "a"}, {DB: "d", Table: "t", Column: "b"}}, cat, nil)
	if err == nil || !strings.Contains(err.Error(), "d.t.a") || !strings.Contains(err.Error(), "d.t.b") {
		t.Errorf("err = %v, want both columns", err)
	}
}
