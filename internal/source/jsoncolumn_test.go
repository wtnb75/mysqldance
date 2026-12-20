package source

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

func TestJSONValidColumn(t *testing.T) {
	tests := []struct {
		clause string
		want   string
		ok     bool
	}{
		{"json_valid(`doc`)", "doc", true},
		{"JSON_VALID(`doc`)", "doc", true},
		{"  json_valid( `doc` )  ", "doc", true},
		{"(json_valid(`doc`))", "doc", true},
		{"json_valid(doc)", "doc", true},
		{"json_valid(`a``b`)", "a`b", true},
		{"json_valid(`a b`)", "a b", true},
		// Not the whole check, or not a column on its own.
		{"json_valid(`a`) AND `x` > 0", "", false},
		{"`x` > 0 AND json_valid(`a`)", "", false},
		{"json_valid(`a`) OR json_valid(`b`)", "", false},
		{"json_valid(concat(`a`,`b`))", "", false},
		{"json_valid(`a`,`b`)", "", false},
		{"json_valid(`t`.`a`)", "", false},
		{"not json_valid(`a`)", "", false},
		{"json_valid()", "", false},
		{"json_valid(`a`", "", false},
		{"json_valid(`a)", "", false},
		{"json_valid('a')", "", false},
		{"json_length(`a`) > 0", "", false},
		{"", "", false},
	}
	for _, c := range tests {
		got, ok := jsonValidColumn(c.clause)
		if got != c.want || ok != c.ok {
			t.Errorf("jsonValidColumn(%q) = %q, %v; want %q, %v", c.clause, got, ok, c.want, c.ok)
		}
	}
}

func TestJSONColumnSet(t *testing.T) {
	checks := []CheckDef{
		{Name: "doc", Clause: "json_valid(`Doc`)", Enforced: true},
		{Name: "other", Clause: "json_valid(`m`) AND `n` > 0", Enforced: true},
		{Name: "p", Clause: "json_valid(`p`)", Enforced: false},
		{Name: "n", Clause: "json_valid(`n`)", Enforced: true},
	}
	// n is not a longtext column, m has only a compound check, p's is not enforced.
	got := jsonColumnSet(checks, []string{"doc", "m", "p"})
	want := map[string]bool{"doc": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("jsonColumnSet = %v, want %v", got, want)
	}
	if got := jsonColumnSet(nil, []string{"doc"}); len(got) != 0 {
		t.Errorf("jsonColumnSet without a check = %v", got)
	}
}

// The columns a JSON alias marks are JSON for the rules and for the rows.
func TestJSONAliasColumnTypeName(t *testing.T) {
	def := TableDef{Columns: []ColumnDef{
		{Name: "id", DataType: "int", Type: "int"},
		{Name: "doc", DataType: "longtext", Type: "longtext", JSON: true},
		{Name: "memo", DataType: "longtext", Type: "longtext"},
	}}
	tables := CatalogTables([]Object{{Name: "t", Def: def}})
	var got []string
	for _, c := range tables[0].Columns {
		got = append(got, c.TypeName)
	}
	if want := []string{"INT", "JSON", "TEXT"}; !reflect.DeepEqual(got, want) {
		t.Errorf("catalog type names = %v, want %v", got, want)
	}

	s := &Snapshot{}
	cols, err := s.tableColumns(context.Background(), "t", []columnRow{
		{name: "id", dataType: "int", columnType: "int"},
		{name: "doc", dataType: "longtext", columnType: "longtext", json: true},
		{name: "memo", dataType: "longtext", columnType: "longtext"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []sqlvalue.Column{{Name: "id", TypeName: "INT"}, {Name: "doc", TypeName: "JSON"}, {Name: "memo", TypeName: "TEXT"}}
	if !reflect.DeepEqual(cols, want) {
		t.Errorf("tableColumns = %v, want %v", cols, want)
	}
}

// paths pass for a column marked as JSON and keep failing for any other
// LONGTEXT column.
func TestJSONAliasPathsValidate(t *testing.T) {
	def := TableDef{Columns: []ColumnDef{
		{Name: "doc", DataType: "longtext", Type: "longtext", JSON: true},
		{Name: "memo", DataType: "longtext", Type: "longtext"},
	}}
	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{"shop": CatalogTables([]Object{{Name: "t", Def: def}})}}
	reg := mask.DefaultRegistry()
	check := func(col string) error {
		src := "version: 1\nrules:\n  shop.t." + col + ":\n    paths:\n      $.a:\n        use: nullify\n"
		r, err := mask.Parse([]byte(src), reg)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		return r.Validate(cat, reg)
	}
	if err := check("doc"); err != nil {
		t.Errorf("paths on the JSON alias column: %v", err)
	}
	if err := check("memo"); err == nil || !strings.Contains(err.Error(), "JSON column") {
		t.Errorf("paths on a plain LONGTEXT column: err = %v", err)
	}
}

// A rule for the whole column keeps working on a JSON alias column (it passed
// as LONGTEXT before B-205).
func TestJSONAliasWholeColumnRules(t *testing.T) {
	def := TableDef{Columns: []ColumnDef{
		{Name: "doc", DataType: "longtext", Type: "longtext", JSON: true, CharacterSet: "utf8mb4"},
	}}
	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{"shop": CatalogTables([]Object{{Name: "t", Def: def}})}}
	reg := mask.DefaultRegistry()
	for _, rule := range []string{"use: fixed\n    value: x", "use: hash_keep_shape", "use: hash_email"} {
		src := "version: 1\nrules:\n  shop.t.doc:\n    " + rule + "\n"
		r, err := mask.Parse([]byte(src), reg)
		if err != nil {
			t.Fatalf("Parse %q: %v", rule, err)
		}
		if err := r.Validate(cat, reg); err != nil && strings.Contains(err.Error(), "does not apply") {
			t.Errorf("%q on the JSON alias column: %v", rule, err)
		}
	}
}

// TestMariaDBJSONColumnType checks, on a real server, which LONGTEXT columns the
// catalog reads as JSON (for the rules and for the rows): on MariaDB the ones
// made as JSON, in both of the catalog readers; on any other server none.
func TestMariaDBJSONColumnType(t *testing.T) {
	cfg, db, conn := testDB(t)
	maria := isMariaDB(t, conn)
	// A JSON column is what MariaDB spells with a CHECK; on MySQL 5.5 and 5.6 it
	// does not exist, and the CHECK of the others is not read at all.
	if !maria {
		t.Skip("the JSON alias is MariaDB's; other servers have no such column to read")
	}
	mustExec(t, conn,
		"CREATE TABLE t (id INT PRIMARY KEY, doc JSON NULL, Memo LONGTEXT NULL, other LONGTEXT NULL,"+
			" mixed LONGTEXT NULL, own LONGTEXT NULL, vc VARCHAR(10) NULL,"+
			" CHECK (json_valid(other) AND LENGTH(other) > 0), CHECK (json_valid(mixed) OR mixed IS NULL),"+
			" CONSTRAINT own_json CHECK (json_valid(own)))",
	)
	s := openSnapshot(t, cfg, db)
	want := map[string]string{"id": "INT", "doc": "JSON", "Memo": "TEXT", "other": "TEXT", "mixed": "TEXT", "own": "JSON", "vc": "VARCHAR"}
	ti := tableByName(t, s, "t")
	got := map[string]string{}
	for _, c := range ti.Columns {
		got[c.Name] = c.TypeName
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Tables type names = %v, want %v", got, want)
	}
	objects, err := s.Objects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	for _, tbl := range CatalogTables(objects) {
		for _, c := range tbl.Columns {
			got[c.Name] = c.TypeName
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("catalog type names = %v, want %v", got, want)
	}
}
