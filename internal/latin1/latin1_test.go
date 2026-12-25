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
	got, err := ParseSpecs([]string{"d.t.a=utf8", "*.*.*=cp932", "d.dotted.name.a=eucjp", "*.t.*=utf8", "d.u.x=y=cp932"})
	if err != nil {
		t.Fatalf("ParseSpecs: %v", err)
	}
	want := []Spec{
		{Text: "d.t.a=utf8", DB: "d", Table: "t", Column: "a", Encoding: UTF8},
		{Text: "*.*.*=cp932", DB: "*", Table: "*", Column: "*", Encoding: CP932},
		// The table is what lies between the first and the last dot, as with --exclude-table.
		{Text: "d.dotted.name.a=eucjp", DB: "d", Table: "dotted.name", Column: "a", Encoding: EUCJP},
		{Text: "*.t.*=utf8", DB: "*", Table: "t", Column: "*", Encoding: UTF8},
		// The encoding is what follows the last =, so a column name may hold one.
		{Text: "d.u.x=y=cp932", DB: "d", Table: "u", Column: "x=y", Encoding: CP932},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseSpecs = %+v, want %+v", got, want)
	}
	if got, err := ParseSpecs(nil); err != nil || got != nil {
		t.Errorf("ParseSpecs(nil) = %v, %v; want nil, nil", got, err)
	}
}

func TestParseSpecsErrors(t *testing.T) {
	for _, tt := range []struct{ spec, want string }{
		{"", "DB.TABLE.COLUMN=ENC"},
		{"a", "DB.TABLE.COLUMN=ENC"},
		{"d.t.a", "DB.TABLE.COLUMN=ENC"},
		{"=utf8", "DB.TABLE.COLUMN"},
		{"d.t.a=", "utf8, cp932 or eucjp"},
		{"d.t.a=shift_jis", "utf8, cp932 or eucjp"},
		{".t.c=utf8", "DB.TABLE.COLUMN"},
		{"d..c=utf8", "DB.TABLE.COLUMN"},
		{"d.t.=utf8", "DB.TABLE.COLUMN"},
		{"..=utf8", "DB.TABLE.COLUMN"},
	} {
		_, err := ParseSpecs([]string{"d.t.a=utf8", tt.spec})
		if err == nil {
			t.Errorf("ParseSpecs(%q) succeeded", tt.spec)
			continue
		}
		if !strings.Contains(err.Error(), tt.want) {
			t.Errorf("ParseSpecs(%q) = %v, want it to contain %q", tt.spec, err, tt.want)
		}
	}
}

func TestParseUTF8Specs(t *testing.T) {
	got, err := ParseUTF8Specs([]string{"d.t.a", "*.*.*", "d.dotted.name.a", "*.t.*", "d.u.x=y"})
	if err != nil {
		t.Fatalf("ParseUTF8Specs: %v", err)
	}
	want := []Spec{
		{Text: "d.t.a", DB: "d", Table: "t", Column: "a", Encoding: UTF8},
		{Text: "*.*.*", DB: "*", Table: "*", Column: "*", Encoding: UTF8},
		{Text: "d.dotted.name.a", DB: "d", Table: "dotted.name", Column: "a", Encoding: UTF8},
		{Text: "*.t.*", DB: "*", Table: "t", Column: "*", Encoding: UTF8},
		{Text: "d.u.x=y", DB: "d", Table: "u", Column: "x=y", Encoding: UTF8},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseUTF8Specs = %+v, want %+v", got, want)
	}
	if got, err := ParseUTF8Specs(nil); err != nil || got != nil {
		t.Errorf("ParseUTF8Specs(nil) = %v, %v; want nil, nil", got, err)
	}
	for _, spec := range []string{"", "a", "a.b", ".t.c", "d..c", "d.t.", ".."} {
		_, err := ParseUTF8Specs([]string{"d.t.a", spec})
		if err == nil {
			t.Errorf("ParseUTF8Specs(%q) succeeded", spec)
			continue
		}
		if !strings.Contains(err.Error(), "DB.TABLE.COLUMN") {
			t.Errorf("ParseUTF8Specs(%q) = %v, want the expected form named", spec, err)
		}
	}
}

// resolve parses bare specs as --latin1-as-utf8 does.
func resolve(t *testing.T, cat mask.Catalog, specs ...string) ([]Resolved, error) {
	t.Helper()
	parsed, err := ParseUTF8Specs(specs)
	if err != nil {
		t.Fatalf("ParseUTF8Specs(%q): %v", specs, err)
	}
	return Resolve(parsed, cat)
}

func TestResolve(t *testing.T) {
	for _, tt := range []struct {
		name  string
		specs []string
		want  []Resolved
	}{
		{"one column", []string{"d.t.a"}, []Resolved{{Column{"d", "t", "a"}, UTF8}}},
		{"every column, latin1 only", []string{"*.*.*"}, []Resolved{
			{Column{"d", "dotted.name", "a"}, UTF8},
			{Column{"d", "g", "a"}, UTF8},
			{Column{"d", "t", "a"}, UTF8},
			{Column{"d", "t", "c"}, UTF8},
			{Column{"d", "u", "a"}, UTF8},
			{Column{"e", "t", "a"}, UTF8},
		}},
		{"all of a table", []string{"d.t.*"}, []Resolved{{Column{"d", "t", "a"}, UTF8}, {Column{"d", "t", "c"}, UTF8}}},
		{"all of a database", []string{"e.*.*"}, []Resolved{{Column{"e", "t", "a"}, UTF8}}},
		{"a column of every table", []string{"*.t.a"}, []Resolved{{Column{"d", "t", "a"}, UTF8}, {Column{"e", "t", "a"}, UTF8}}},
		{"table with a dot", []string{"d.dotted.name.a"}, []Resolved{{Column{"d", "dotted.name", "a"}, UTF8}}},
		{"two specs that overlap give the column once", []string{"d.t.a", "d.t.*", "d.t.a"}, []Resolved{{Column{"d", "t", "a"}, UTF8}, {Column{"d", "t", "c"}, UTF8}}},
		{"order does not depend on the order of the specs", []string{"e.t.a", "d.u.a", "d.t.c"}, []Resolved{{Column{"d", "t", "c"}, UTF8}, {Column{"d", "u", "a"}, UTF8}, {Column{"e", "t", "a"}, UTF8}}},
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

// A new-flag spec carries its encoding to the resolved columns.
func TestResolveKeepsTheEncoding(t *testing.T) {
	parsed, err := ParseSpecs([]string{"d.t.a=cp932", "e.t.a=eucjp", "d.u.a=utf8"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(parsed, testCatalog())
	if err != nil {
		t.Fatal(err)
	}
	want := []Resolved{
		{Column{"d", "t", "a"}, CP932},
		{Column{"d", "u", "a"}, UTF8},
		{Column{"e", "t", "a"}, EUCJP},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Resolve = %v, want %v", got, want)
	}
}

// The same column named with two different encodings is an error; the same
// encoding repeated is not.
func TestResolveRefusesTwoEncodingsForOneColumn(t *testing.T) {
	parsed, err := ParseSpecs([]string{"d.t.a=cp932", "d.t.*=eucjp"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Resolve(parsed, testCatalog())
	if err == nil {
		t.Fatal("Resolve succeeded, want an error")
	}
	for _, want := range []string{"d.t.a", "cp932", "eucjp", "d.t.a=cp932", "d.t.*=eucjp"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	// The same encoding twice, even across encodings the alias and the flag
	// each know, is fine.
	parsed, err = ParseSpecs([]string{"d.t.a=cp932", "d.t.*=cp932", "e.t.a=utf8"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(parsed, testCatalog()); err != nil {
		t.Errorf("same encoding twice: %v", err)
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
	if err != nil || !reflect.DeepEqual(got, []Resolved{{Column{"d", "t", "a"}, UTF8}}) {
		t.Errorf("column case: Resolve = %v, %v", got, err)
	}
	if _, err := resolve(t, cat, "D.T.a"); err == nil {
		t.Error("D.T.a matched on a server that tells names apart by case")
	}
	cat.FoldTableCase = true
	got, err = resolve(t, cat, "D.T.a")
	if err != nil || !reflect.DeepEqual(got, []Resolved{{Column{"d", "t", "a"}, UTF8}}) {
		t.Errorf("folded: Resolve = %v, %v; want the catalog's spelling", got, err)
	}
}

func TestResolveNoSpecs(t *testing.T) {
	got, err := Resolve(nil, testCatalog())
	if err != nil || got != nil {
		t.Errorf("Resolve(nil) = %v, %v; want nil, nil", got, err)
	}
}
