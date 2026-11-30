package latin1

import (
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

func col(name, charset string) mask.CatalogColumn {
	return mask.CatalogColumn{Name: name, CharacterSet: charset}
}

func testCatalog() mask.Catalog {
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{
		"d": {
			{Name: "t", Columns: []mask.CatalogColumn{col("id", ""), col("a", "latin1"), col("b", "utf8mb4"), col("c", "latin1")}},
			{Name: "u", Columns: []mask.CatalogColumn{col("a", "latin1"), col("n", "")}},
			{Name: "v", View: true, Columns: []mask.CatalogColumn{col("a", "latin1")}},
			{Name: "skipped", Excluded: true, Columns: []mask.CatalogColumn{col("a", "latin1")}},
			{Name: "nodata", NoData: true},
			{Name: "g", Columns: []mask.CatalogColumn{
				{Name: "gen", CharacterSet: "latin1", Generated: true}, col("a", "latin1")}},
			{Name: "dotted.name", Columns: []mask.CatalogColumn{col("a", "latin1")}},
		},
		"e": {
			{Name: "t", Columns: []mask.CatalogColumn{col("a", "latin1"), col("b", "utf8mb4")}},
		},
		"onlyutf8": {
			{Name: "t", Columns: []mask.CatalogColumn{col("a", "utf8mb4")}},
		},
	}}
}

func TestParseSpecs(t *testing.T) {
	got, err := ParseSpecs([]string{"d.t.a", "*.*.*", "d.dotted.name.a", "*.t.*"})
	if err != nil {
		t.Fatalf("ParseSpecs: %v", err)
	}
	want := []Spec{
		{Text: "d.t.a", DB: "d", Table: "t", Column: "a"},
		{Text: "*.*.*", DB: "*", Table: "*", Column: "*"},
		// The table is what lies between the first and the last dot, as with --exclude-table.
		{Text: "d.dotted.name.a", DB: "d", Table: "dotted.name", Column: "a"},
		{Text: "*.t.*", DB: "*", Table: "t", Column: "*"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseSpecs = %+v, want %+v", got, want)
	}
	if got, err := ParseSpecs(nil); err != nil || got != nil {
		t.Errorf("ParseSpecs(nil) = %v, %v; want nil, nil", got, err)
	}
}

func TestParseSpecsErrors(t *testing.T) {
	for _, spec := range []string{"", "a", "a.b", ".t.c", "d..c", "d.t.", ".."} {
		_, err := ParseSpecs([]string{"d.t.a", spec})
		if err == nil {
			t.Errorf("ParseSpecs(%q) succeeded", spec)
			continue
		}
		if !strings.Contains(err.Error(), "DB.TABLE.COLUMN") {
			t.Errorf("ParseSpecs(%q) = %v, want the expected form named", spec, err)
		}
	}
}

func resolve(t *testing.T, cat mask.Catalog, specs ...string) ([]Column, error) {
	t.Helper()
	parsed, err := ParseSpecs(specs)
	if err != nil {
		t.Fatalf("ParseSpecs(%q): %v", specs, err)
	}
	return Resolve(parsed, cat)
}

func TestResolve(t *testing.T) {
	for _, tt := range []struct {
		name  string
		specs []string
		want  []Column
	}{
		{"one column", []string{"d.t.a"}, []Column{{"d", "t", "a"}}},
		{"every column, latin1 only", []string{"*.*.*"}, []Column{
			{"d", "dotted.name", "a"}, {"d", "g", "a"}, {"d", "t", "a"}, {"d", "t", "c"}, {"d", "u", "a"}, {"e", "t", "a"}}},
		{"all of a table", []string{"d.t.*"}, []Column{{"d", "t", "a"}, {"d", "t", "c"}}},
		{"all of a database", []string{"e.*.*"}, []Column{{"e", "t", "a"}}},
		{"a column of every table", []string{"*.t.a"}, []Column{{"d", "t", "a"}, {"e", "t", "a"}}},
		{"table with a dot", []string{"d.dotted.name.a"}, []Column{{"d", "dotted.name", "a"}}},
		{"two specs that overlap give the column once", []string{"d.t.a", "d.t.*", "d.t.a"}, []Column{{"d", "t", "a"}, {"d", "t", "c"}}},
		{"order does not depend on the order of the specs", []string{"e.t.a", "d.u.a", "d.t.c"}, []Column{{"d", "t", "c"}, {"d", "u", "a"}, {"e", "t", "a"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolve(t, testCatalog(), tt.specs...)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Resolve = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		spec string
		want string
	}{
		{"unknown database", "nodb.t.a", "matches no column"},
		{"unknown table", "d.nope.a", "matches no column"},
		{"unknown column", "d.t.nope", "matches no column"},
		{"unknown column under a wildcard", "*.*.nope", "matches no column"},
		{"not latin1", "d.t.b", "not latin1"},
		{"not latin1, no charset", "d.t.id", "not latin1"},
		{"wildcard finds no latin1 column", "onlyutf8.*.*", "no latin1 column"},
		{"wildcard finds only non-latin1 columns of that name", "*.*.b", "no latin1 column"},
		{"a view", "d.v.a", "matches no column"},
		{"an excluded table", "d.skipped.a", "matches no column"},
		{"a table without data", "d.nodata.a", "matches no column"},
		{"a generated column", "d.g.gen", "matches no column"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolve(t, testCatalog(), tt.spec)
			if err == nil {
				t.Fatalf("Resolve(%q) = %v, want an error", tt.spec, got)
			}
			if !strings.Contains(err.Error(), tt.spec) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Resolve(%q) = %v, want it to name the spec and say %q", tt.spec, err, tt.want)
			}
		})
	}
}

func TestResolveReportsEveryBadSpec(t *testing.T) {
	_, err := resolve(t, testCatalog(), "d.t.a", "d.t.b", "d.nope.a")
	if err == nil {
		t.Fatal("Resolve succeeded")
	}
	for _, want := range []string{"d.t.b", "d.nope.a"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "d.t.a:") {
		t.Errorf("error names the good spec d.t.a: %v", err)
	}
}

func TestResolveFoldsCaseLikeTheServer(t *testing.T) {
	cat := testCatalog()
	// Column names are never case-sensitive; databases and tables are when the server is.
	got, err := resolve(t, cat, "d.t.A")
	if err != nil || !reflect.DeepEqual(got, []Column{{"d", "t", "a"}}) {
		t.Errorf("column case: Resolve = %v, %v", got, err)
	}
	if _, err := resolve(t, cat, "D.T.a"); err == nil {
		t.Error("D.T.a matched on a server that tells names apart by case")
	}
	cat.FoldTableCase = true
	got, err = resolve(t, cat, "D.T.a")
	if err != nil || !reflect.DeepEqual(got, []Column{{"d", "t", "a"}}) {
		t.Errorf("folded: Resolve = %v, %v; want the catalog's spelling", got, err)
	}
}

func TestResolveNoSpecs(t *testing.T) {
	got, err := Resolve(nil, testCatalog())
	if err != nil || got != nil {
		t.Errorf("Resolve(nil) = %v, %v; want nil, nil", got, err)
	}
}
