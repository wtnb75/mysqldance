package mask

import (
	"testing"

	"mysqldance/internal/sqlvalue"
)

// TestMaskAndTheOriginalBytes runs real rules over a row whose cp932 cells carry
// the original bytes of a value utf8mb4 could not give back (B-233). The rules read
// the value as it is read from the server ("?"). A rule that builds a new value
// (fixed) leaves no original bytes; keep, and a column with no rule, leave the cell
// as it was, so it keeps them.
func TestMaskAndTheOriginalBytes(t *testing.T) {
	cat := Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "t",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("kept", "VARCHAR", "varchar(20)", "varchar", "cp932", true),
			col("fixed", "VARCHAR", "varchar(20)", "varchar", "cp932", true),
			col("plain", "VARCHAR", "varchar(20)", "varchar", "cp932", true),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
	}}}}
	plan, err := resolveRules(t, cat,
		"version: 1\nrules:\n  shop.t.kept:\n    use: keep\n  shop.t.fixed:\n    use: fixed\n    value: masked\n", nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	cols := []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "kept", TypeName: "VARCHAR", CharacterSet: "cp932"},
		{Name: "fixed", TypeName: "VARCHAR", CharacterSet: "cp932"},
		{Name: "plain", TypeName: "VARCHAR", CharacterSet: "cp932"},
	}
	fn, err := plan.Table("shop", "t", cols)
	if err != nil {
		t.Fatal(err)
	}
	if fn == nil {
		t.Fatal("the plan has no function for the table (the fixed rule is lost)")
	}
	cell := func() sqlvalue.Value {
		return sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40})
	}
	row := []sqlvalue.Value{sqlvalue.NewValue("INT", []byte("1"), false), cell(), cell(), cell()}
	if err := fn(row); err != nil {
		t.Fatal(err)
	}
	if got := string(row[2].Bytes()); got != "masked" {
		t.Errorf("fixed column = %q, want %q", got, "masked")
	}
	for i, want := range map[int]bool{1: true, 2: false, 3: true} {
		orig, cs, ok := row[i].Original()
		if ok != want {
			t.Errorf("column %s: Original() ok = %v (%x, %q), want %v", cols[i].Name, ok, orig, cs, want)
		}
		if ok && (cs != "cp932" || string(orig) != "\x85\x40") {
			t.Errorf("column %s: Original() = %x, %q", cols[i].Name, orig, cs)
		}
	}
}
