package mask

import (
	"reflect"
	"strings"
	"testing"
)

// foldedCatalog is a parent and a child (database d, and a second parent in p)
// whose key columns have the given collation ("" for a column without one).
func foldedCatalog(collation string) Catalog {
	col := func(name, coll string) CatalogColumn {
		return CatalogColumn{Name: name, TypeName: "VARCHAR", ColumnType: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: coll}
	}
	num := CatalogColumn{Name: "n", TypeName: "INT", ColumnType: "int", DataType: "int"}
	return Catalog{Databases: map[string][]CatalogTable{
		"d": {
			{Name: "parent", Columns: []CatalogColumn{col("code", collation), col("id2", collation), num}},
			{Name: "child", Columns: []CatalogColumn{col("pcode", collation), col("pid2", collation), num},
				ForeignKeys: []CatalogFK{{Name: "fk", Columns: []string{"pcode", "pid2"}, RefDB: "d", RefTable: "parent", RefColumns: []string{"code", "id2"}}}},
		},
	}}
}

func TestFoldedKeys(t *testing.T) {
	reg := DefaultRegistry()
	rule := func(spec, use string) string { return "  " + spec + ":\n    use: " + use + "\n" }
	both := func(use string) string { return rule("d.parent.code", use) + rule("d.child.pcode", use) }
	want := func(bytes ...bool) []FoldedKey {
		return []FoldedKey{{
			Name: "fk", DB: "d", Table: "child", Columns: []string{"pcode", "pid2"},
			RefDB: "d", RefTable: "parent", RefColumns: []string{"code", "id2"}, Bytes: bytes,
		}}
	}
	for _, c := range []struct {
		name, collation, rules string
		want                   []FoldedKey
	}{
		{"ci", "utf8mb4_general_ci", both("hash_keep_shape"), want(true, false)},
		{"both columns", "utf8mb4_general_ci", both("hash_keep_shape") + rule("d.parent.id2", "hash_bytes") + rule("d.child.pid2", "hash_bytes"), want(true, true)},
		{"case-sensitive but pad space", "utf8mb4_uca1400_as_cs", both("hash_keep_shape"), want(true, false)},
		{"bin", "utf8mb4_bin", both("hash_keep_shape"), nil},
		{"binary", "binary", both("hash_keep_shape"), nil},
		{"no collation", "", both("hash_keep_shape"), nil},
		{"no rules", "utf8mb4_general_ci", rule("d.parent.n", "nullify"), nil},
		{"keep", "utf8mb4_general_ci", both("keep"), nil},
		{"hash_uuid", "utf8mb4_general_ci", both("hash_uuid"), nil},
		{"hash_ulid", "utf8mb4_general_ci", both("hash_ulid"), nil},
		{"fixed", "utf8mb4_general_ci", both("fixed\n    value: x"), nil},
		{"nullify", "utf8mb4_general_ci", both("nullify") + rule("d.parent.id2", "hash_bytes") + rule("d.child.pid2", "hash_bytes"), nil},
		// The child is NULL, so it references nothing, whatever the parent has.
		{"nullify on the child only", "utf8mb4_general_ci", both("hash_keep_shape") + rule("d.child.pid2", "nullify"), nil},
		{"one side", "utf8mb4_general_ci", rule("d.child.pcode", "hash_keep_shape"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			rules, err := Parse([]byte("version: 1\nrules:\n"+c.rules), reg)
			if err != nil {
				t.Fatal(err)
			}
			if got := rules.FoldedKeys(foldedCatalog(c.collation), reg); !reflect.DeepEqual(got, c.want) {
				t.Errorf("FoldedKeys = %+v, want %+v", got, c.want)
			}
		})
	}
}

// A child that puts no rows in the output is not looked at, and the order of the
// keys follows the names of the databases, not that of a map.
func TestFoldedKeysChildrenAndOrder(t *testing.T) {
	reg := DefaultRegistry()
	cat := foldedCatalog("utf8mb4_general_ci")
	child := cat.Databases["d"][1]
	for _, db := range []string{"z", "a", "m"} {
		cat.Databases[db] = []CatalogTable{child}
	}
	excluded := child
	excluded.Excluded = true
	noData := child
	noData.NoData = true
	cat.Databases["x"] = []CatalogTable{excluded, noData}
	var src strings.Builder
	src.WriteString("version: 1\nrules:\n  d.parent.code:\n    use: hash_keep_shape\n")
	for _, db := range []string{"a", "d", "m", "z"} {
		src.WriteString("  " + db + ".child.pcode:\n    use: hash_keep_shape\n")
	}
	rules, err := Parse([]byte(src.String()), reg)
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		var got []string
		for _, k := range rules.FoldedKeys(cat, reg) {
			got = append(got, k.DB)
		}
		if want := []string{"a", "d", "m", "z"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("databases = %v, want %v", got, want)
		}
	}
}
