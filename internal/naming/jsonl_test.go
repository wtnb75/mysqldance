package naming

import (
	"strings"
	"testing"
)

// The names of --format jsonl: <db>.00-schema.json and
// <db>.10-data.<table>.jsonl, with the part numbers of --rows-per-file.
func TestJSONLPlanNames(t *testing.T) {
	p := NewPlanWith("shop", []string{"orders"}, PlanOptions{JSONL: true})
	if got, want := p.SchemaFile(), "shop.00-schema.json"; got != want {
		t.Errorf("SchemaFile = %q, want %q", got, want)
	}
	if got, want := p.DataFile("orders"), "shop.10-data.orders.jsonl"; got != want {
		t.Errorf("DataFile = %q, want %q", got, want)
	}
	got := p.DataFileParts("orders", 3)
	want := []string{"shop.10-data.orders.0001.jsonl", "shop.10-data.orders.0002.jsonl", "shop.10-data.orders.0003.jsonl"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("DataFileParts = %q, want %q", got, want)
	}
	// Escaping is the one of the SQL files.
	if got, want := p.DataFile("a.b"), "shop.10-data.a%2Eb.jsonl"; got != want {
		t.Errorf("escaped DataFile = %q, want %q", got, want)
	}
}

// A long name is shortened with the lengths of .json/.jsonl in mind, so every
// jsonl file name stays within MaxFileNameBytes.
func TestJSONLNameShortening(t *testing.T) {
	table := strings.Repeat("t", 400)
	p := NewPlanWith("db", []string{table}, PlanOptions{JSONL: true})
	if !p.TableShortened(table, 1) || !p.TableShortened(table, 12000) {
		t.Fatal("the table part was not shortened; the test does not cover it")
	}
	for _, n := range append([]string{p.SchemaFile()}, p.DataFileParts(table, 12000)...) {
		if len(n) > MaxFileNameBytes {
			t.Errorf("%q: %d bytes, want at most %d", n, len(n), MaxFileNameBytes)
		}
	}
	if got := p.DataFile(table); got != "db.10-data."+p.TableComponent(table, 1)+".jsonl" {
		t.Errorf("DataFile = %q", got)
	}
}

// Both formats own the names of the other, so switching --format removes the
// files left from the earlier format.
func TestJSONLIsOwnedAcrossFormats(t *testing.T) {
	sqlPlan := NewPlan("db", []string{"t"})
	jsonlPlan := NewPlanWith("db", []string{"t"}, PlanOptions{JSONL: true})
	jsonlNames := []string{"db.00-schema.json", "db.10-data.t.jsonl", "db.10-data.t.0001.jsonl"}
	for _, n := range jsonlNames {
		if !sqlPlan.IsOwned(n) {
			t.Errorf("SQL plan IsOwned(%q) = false", n)
		}
		if !jsonlPlan.IsOwned(n) {
			t.Errorf("JSONL plan IsOwned(%q) = false", n)
		}
	}
	for _, n := range []string{sqlPlan.SchemaFile(), sqlPlan.DataFile("t"), sqlPlan.DataFileParts("t", 2)[1]} {
		if !jsonlPlan.IsOwned(n) {
			t.Errorf("JSONL plan IsOwned(%q) = false", n)
		}
	}
	for _, n := range []string{"other.00-schema.json", "other.10-data.t.jsonl"} {
		if sqlPlan.IsOwned(n) {
			t.Errorf("SQL plan IsOwned(%q) = true", n)
		}
	}
	if !sqlPlan.IsOwned("db.00-schema.json.gz") || !sqlPlan.IsOwned("db.10-data.t.jsonl.gz") {
		t.Error("IsOwned does not count the names with .gz appended")
	}
	if !IsOwnedBy("db.00-schema.json", "db") || !IsOwnedBy("db.10-data.t.jsonl", "db") {
		t.Error("IsOwnedBy does not own the jsonl names")
	}
}

// ParseFile tells the jsonl schema and data files apart from the SQL ones.
func TestJSONLParseFile(t *testing.T) {
	cases := []struct {
		file string
		want ParsedFile
		ok   bool
	}{
		{"shop.00-schema.json", ParsedFile{DB: "shop", Kind: KindSchemaJSON}, true},
		{"shop.10-data.orders.jsonl", ParsedFile{DB: "shop", Kind: KindDataJSONL, Table: "orders"}, true},
		{"shop.10-data.orders.0002.jsonl", ParsedFile{DB: "shop", Kind: KindDataJSONL, Table: "orders", Part: 2}, true},
		{"shop.10-data.a%2Eb.jsonl", ParsedFile{DB: "shop", Kind: KindDataJSONL, Table: "a%2Eb"}, true},
		{"shop.10-data.orders.12.jsonl", ParsedFile{}, false},
		{"shop.10-data..jsonl", ParsedFile{}, false},
		{"shop.10-data.jsonl", ParsedFile{}, false},
		{"shop.00-schema.json.txt", ParsedFile{}, false},
		{"shop.10-data.orders.json", ParsedFile{}, false},
	}
	for _, c := range cases {
		got, ok := ParseFile(c.file)
		if ok != c.ok || got != c.want {
			t.Errorf("ParseFile(%q) = %+v, %v; want %+v, %v", c.file, got, ok, c.want, c.ok)
		}
	}
}

// ParseFile reads back every name a jsonl Plan makes.
func TestJSONLParseFileInvertsPlanNames(t *testing.T) {
	plan := NewPlanWith("shop", []string{"orders"}, PlanOptions{JSONL: true})
	db := plan.DBComponent()
	check := func(file string, want ParsedFile) {
		t.Helper()
		got, ok := ParseFile(file)
		if !ok || got != want {
			t.Errorf("ParseFile(%q) = %+v, %v; want %+v", file, got, ok, want)
		}
	}
	check(plan.SchemaFile(), ParsedFile{DB: db, Kind: KindSchemaJSON})
	check(plan.DataFile("orders"), ParsedFile{DB: db, Kind: KindDataJSONL, Table: "orders"})
	for i, f := range plan.DataFileParts("orders", 12000) {
		if i%4000 != 0 {
			continue
		}
		check(f, ParsedFile{DB: db, Kind: KindDataJSONL, Table: plan.TableComponent("orders", 12000), Part: i + 1})
	}
}

// OtherSchemaFile returns the schema file name of the other format, with the
// names that format would get for the same database and tables (B-299).
func TestOtherSchemaFile(t *testing.T) {
	for name, c := range map[string]struct {
		plan *Plan
		want string
	}{
		"sql to json":    {NewPlanWith("shop", []string{"orders"}, PlanOptions{}), "shop.00-schema.json"},
		"json to sql":    {NewPlanWith("shop", []string{"orders"}, PlanOptions{JSONL: true}), "shop.00-schema.sql"},
		"sql gzip":       {NewPlanWith("shop", nil, PlanOptions{Gzip: true}), "shop.00-schema.json.gz"},
		"json to sql gz": {NewPlanWith("shop", nil, PlanOptions{JSONL: true, Gzip: true}), "shop.00-schema.sql.gz"},
	} {
		if got := c.plan.OtherSchemaFile(); got != c.want {
			t.Errorf("%s: OtherSchemaFile = %q, want %q", name, got, c.want)
		}
	}
	// A database name shortened for one format is shortened for the other too.
	long := strings.Repeat("d", 300)
	sqlPlan := NewPlanWith(long, []string{"t"}, PlanOptions{})
	jsonlPlan := NewPlanWith(long, []string{"t"}, PlanOptions{JSONL: true})
	if sqlPlan.OtherSchemaFile() != jsonlPlan.SchemaFile() || jsonlPlan.OtherSchemaFile() != sqlPlan.SchemaFile() {
		t.Errorf("shortened: sql.Other = %q, jsonl.Schema = %q; jsonl.Other = %q, sql.Schema = %q",
			sqlPlan.OtherSchemaFile(), jsonlPlan.SchemaFile(), jsonlPlan.OtherSchemaFile(), sqlPlan.SchemaFile())
	}
}
