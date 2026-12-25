package dump

import (
	"testing"

	"mysqldance/internal/latin1"
	"mysqldance/internal/mask"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/sqlvalue"
)

func resolved(cols ...latin1.Column) []latin1.Resolved {
	out := make([]latin1.Resolved, len(cols))
	for i, c := range cols {
		out[i] = latin1.Resolved{Column: c, Encoding: latin1.UTF8}
	}
	return out
}

// The rewrites of the MySQL writer are grouped by database and table (B-127), in
// the order Resolve gives them, and carry what RewriteLatin1Columns reads.
func TestLatin1RewritesByTable(t *testing.T) {
	rw := []latin1.Rewrite{
		{Column: latin1.Column{DB: "d", Table: "t", Column: "a"}, Type: "varchar(5)", From: "latin1_bin", To: "utf8mb4_bin"},
		{Column: latin1.Column{DB: "d", Table: "t", Column: "b"}, Type: "text", From: "latin1_swedish_ci", To: "utf8mb4_general_ci"},
		{Column: latin1.Column{DB: "e", Table: "u", Column: "c"}, Type: "char(1)", From: "latin1_general_ci", To: "utf8mb4_general_ci"},
	}
	got := latin1Rewrites(rw)
	if len(got) != 2 || len(got["d"]) != 1 || len(got["e"]) != 1 {
		t.Fatalf("got %+v", got)
	}
	dt := got["d"]["t"]
	if len(dt) != 2 || dt[0] != (schemafile.ColumnRewrite{Column: "a", Type: "varchar(5)", From: "latin1_bin", To: "utf8mb4_bin"}) || dt[1].Column != "b" {
		t.Errorf("d.t = %+v", dt)
	}
	if latin1Rewrites(nil) != nil {
		t.Error("no rewrites: want nil")
	}
}

// The values of a flagged column are UTF-8 text, so the masks (which decide what a
// column may hold from its character set) must see utf8mb4, in the rows and in the
// catalog the rules are checked against.
func TestLatin1AsUTF8ColumnsAreUTF8ToTheMask(t *testing.T) {
	set := latin1Set(resolved(latin1.Column{DB: "d", Table: "t", Column: "a"}))
	cols := []sqlvalue.Column{
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "latin1"},
		{Name: "b", TypeName: "VARCHAR", CharacterSet: "latin1"},
	}
	got := markLatin1(set, "d", "t", cols)
	if got[0].CharacterSet != "utf8mb4" || got[1].CharacterSet != "latin1" {
		t.Errorf("character sets = %q, %q; want utf8mb4, latin1", got[0].CharacterSet, got[1].CharacterSet)
	}

	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{"d": {
		{Name: "t", Columns: []mask.CatalogColumn{{Name: "a", CharacterSet: "latin1"}, {Name: "b", CharacterSet: "latin1"}}},
		{Name: "u", Columns: []mask.CatalogColumn{{Name: "a", CharacterSet: "latin1"}}},
	}}}
	utf8Catalog(cat, set)
	tt, u := cat.Databases["d"][0], cat.Databases["d"][1]
	if tt.Columns[0].CharacterSet != "utf8mb4" || tt.Columns[1].CharacterSet != "latin1" || u.Columns[0].CharacterSet != "latin1" {
		t.Errorf("catalog = %+v %+v; want only d.t.a changed", tt.Columns, u.Columns)
	}
}

func TestMarkLatin1(t *testing.T) {
	cols := []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "latin1"},
		{Name: "b", TypeName: "VARCHAR", CharacterSet: "latin1"},
	}
	set := latin1Set([]latin1.Resolved{
		{Column: latin1.Column{DB: "d", Table: "t", Column: "a"}, Encoding: latin1.UTF8},
		{Column: latin1.Column{DB: "d", Table: "t", Column: "b"}, Encoding: latin1.CP932},
		{Column: latin1.Column{DB: "d", Table: "u", Column: "b"}, Encoding: latin1.EUCJP},
	})
	got := markLatin1(set, "d", "t", cols)
	if got[1].Latin1Encoding != "utf8" || got[2].Latin1Encoding != "cp932" || got[0].Latin1Encoding != "" {
		t.Errorf("encodings = %q, %q, %q; want '', utf8, cp932", got[0].Latin1Encoding, got[1].Latin1Encoding, got[2].Latin1Encoding)
	}
	if got[1].CharacterSet != "utf8mb4" || got[2].CharacterSet != "utf8mb4" {
		t.Errorf("character sets = %q, %q; want utf8mb4, utf8mb4", got[1].CharacterSet, got[2].CharacterSet)
	}
	// The slice the catalog holds is not changed: it is shared by later reads.
	if cols[1].Latin1Encoding != "" || cols[1].CharacterSet != "latin1" {
		t.Error("markLatin1 changed its argument")
	}
	// Nothing to mark: the columns are returned as they are.
	if again := markLatin1(set, "d", "other", cols); &again[0] != &cols[0] {
		t.Error("a table without a marked column was copied")
	}
	if again := markLatin1(nil, "d", "t", cols); &again[0] != &cols[0] {
		t.Error("no columns at all: the columns were copied")
	}
}
