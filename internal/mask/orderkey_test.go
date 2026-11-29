package mask

import (
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// keyTable is a table whose primary key is the given columns, with every column
// a name of the table.
func keyTable(name string, key []CatalogColumn, extra ...CatalogColumn) CatalogTable {
	cols := append(slicesClone(key), extra...)
	names := make([]string, len(key))
	for i, c := range key {
		names[i] = c.Name
	}
	return CatalogTable{
		Name: name, Columns: cols, OrderBy: names,
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: names}},
	}
}

func slicesClone(in []CatalogColumn) []CatalogColumn { return append([]CatalogColumn(nil), in...) }

func keyCatalog(tables ...CatalogTable) Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": tables}}
}

func strCol(name string) CatalogColumn {
	return col(name, "VARCHAR", "varchar(20)", "varchar", "utf8mb4", false)
}

func intCol(name, colType string) CatalogColumn {
	return col(name, "INT", colType, "int", "", false)
}

func keyRules(table string, columns ...string) string {
	var b strings.Builder
	b.WriteString("version: 1\nrules:\n")
	for _, c := range columns {
		b.WriteString("  shop." + table + "." + c + ":\n    use: hash_keep_shape\n")
	}
	return b.String()
}

func columnsOfTable(tb CatalogTable) []sqlvalue.Column {
	var cols []sqlvalue.Column
	for _, c := range tb.Columns {
		if !c.Generated {
			cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		}
	}
	return cols
}

// hash_keep_shape and hash_email may be used on the key the rows are ordered by,
// since the dump compares the rows on it after the transform and sorts by the
// new value (B-171). fixed gives every row one value, so it stays refused.
func TestTransformOnTheOrderingKey(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	cat := keyCatalog(keyTable("users", []CatalogColumn{strCol("id")}, strCol("name")))
	cases := []struct {
		name, rules, want string
	}{
		{"hash_keep_shape", keyRules("users", "id"), ""},
		{"hash_email", "version: 1\nrules:\n  shop.users.id:\n    use: hash_email\n", ""},
		{"fixed", "version: 1\nrules:\n  shop.users.id:\n    use: fixed\n    value: x\n", "part of the key the rows are ordered by"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := resolveRules(t, cat, c.rules, salt)
			if c.want == "" {
				if err != nil {
					t.Fatalf("Resolve: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// The first NOT NULL unique key is the ordering key of a table without a primary
// key; a transform on it is allowed the same way.
func TestTransformOnTheFirstUniqueKeyThatOrdersRows(t *testing.T) {
	tb := CatalogTable{
		Name:    "t",
		Columns: []CatalogColumn{strCol("code"), strCol("name")},
		OrderBy: []string{"code"},
		Indexes: []CatalogIndex{{Name: "uq_code", Unique: true, Columns: []string{"code"}}},
	}
	plan, err := resolveRules(t, keyCatalog(tb), keyRules("t", "code"), shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	parts, err := plan.Reorder("shop", "t", columnsOfTable(tb))
	if err != nil || len(parts) != 1 || parts[0].Column != "code" {
		t.Fatalf("Reorder = %+v, %v", parts, err)
	}
}

// The primary key is compared after the transform like any unique index.
func TestPrimaryKeyIsAUniqueCheck(t *testing.T) {
	tb := keyTable("users", []CatalogColumn{strCol("id")}, strCol("name"))
	plan, err := resolveRules(t, keyCatalog(tb), keyRules("users", "id"), shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	checks, err := plan.Uniques("shop", "users", columnsOfTable(tb))
	if err != nil {
		t.Fatal(err)
	}
	want := []UniqueCheck{{Index: "PRIMARY", Columns: []string{"id"}, Positions: []int{0}, Fold: []bool{false}}}
	if !reflect.DeepEqual(checks, want) {
		t.Fatalf("checks = %+v, want %+v", checks, want)
	}
}

// A table whose key is not transformed is read as it always was: no check on the
// primary key, and no sort after the read.
func TestTableWithoutATransformedKeyIsUnchanged(t *testing.T) {
	tb := keyTable("users", []CatalogColumn{strCol("id")}, strCol("name"))
	plan, err := resolveRules(t, keyCatalog(tb), keyRules("users", "name"), shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	cols := columnsOfTable(tb)
	if checks, err := plan.Uniques("shop", "users", cols); err != nil || len(checks) != 0 {
		t.Errorf("Uniques = %+v, %v", checks, err)
	}
	if parts, err := plan.Reorder("shop", "users", cols); err != nil || parts != nil {
		t.Errorf("Reorder = %+v, %v", parts, err)
	}
}

// Reorder says how to compare the rows by the new key: the positions of the key
// columns, how each is compared, and whether an integer is unsigned.
func TestReorderParts(t *testing.T) {
	tb := keyTable("t",
		[]CatalogColumn{
			strCol("code"),
			intCol("n", "bigint"),
			intCol("u", "bigint unsigned"),
		},
		strCol("note"))
	rules := "version: 1\nrules:\n  shop.t.code:\n    use: hash_keep_shape\n"
	plan, err := resolveRules(t, keyCatalog(tb), rules, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	got, err := plan.Reorder("shop", "t", columnsOfTable(tb))
	if err != nil {
		t.Fatal(err)
	}
	want := []KeyPart{
		{Column: "code", Position: 0, Kind: KeyString},
		{Column: "n", Position: 1, Kind: KeyInt},
		{Column: "u", Position: 2, Kind: KeyInt, Unsigned: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reorder = %+v, want %+v", got, want)
	}
	if _, err := plan.Reorder("shop", "t", []sqlvalue.Column{{Name: "other"}}); err == nil {
		t.Error("Reorder accepted columns that are not the ones of the rules")
	}
}

// A key that holds a type the dump cannot compare the way the server does (a
// DECIMAL, a date, a BIT) is refused before the dump when one of its columns is
// transformed, whatever column of the key that is.
func TestReorderRefusesTypesItCannotCompare(t *testing.T) {
	for _, other := range []CatalogColumn{
		col("d", "DECIMAL", "decimal(10,2)", "decimal", "", false),
		col("d", "DATE", "date", "date", "", false),
		col("d", "BIT", "bit(8)", "bit", "", false),
		col("d", "DOUBLE", "double", "double", "", false),
		col("d", "ENUM", "enum('a','b')", "enum", "utf8mb4", false),
	} {
		tb := keyTable("t", []CatalogColumn{strCol("code"), other})
		_, err := resolveRules(t, keyCatalog(tb), keyRules("t", "code"), shapeSaltOf(t, shapeSalt))
		if err == nil || !strings.Contains(err.Error(), "cannot sort") || !strings.Contains(err.Error(), `"d"`) {
			t.Errorf("%s: err = %v", other.DataType, err)
		}
	}
	// The same key without a transformed column is read by the server, as before.
	tb := keyTable("t", []CatalogColumn{strCol("code"), col("d", "DATE", "date", "date", "", false)}, strCol("note"))
	if _, err := resolveRules(t, keyCatalog(tb), keyRules("t", "note"), shapeSaltOf(t, shapeSalt)); err != nil {
		t.Errorf("untouched key: %v", err)
	}
}

// The dump sorts strings by the bytes it writes (UTF-8). The server sorts the bytes
// of the column's own character set, which is the same order for ASCII and the
// UTF-8 sets only: not for sjis, and not for latin1 (0x80-0x9F are not U+0080-U+009F).
func TestReorderRefusesCharacterSetsWithAnotherByteOrder(t *testing.T) {
	for _, cs := range []string{"sjis", "latin1", "ujis", "utf16", "gbk"} {
		c := strCol("code")
		c.CharacterSet = cs
		tb := keyTable("t", []CatalogColumn{c}, strCol("note"))
		_, err := resolveRules(t, keyCatalog(tb), keyRules("t", "code"), shapeSaltOf(t, shapeSalt))
		if err == nil || !strings.Contains(err.Error(), "character set") || !strings.Contains(err.Error(), cs) {
			t.Errorf("%s: err = %v", cs, err)
		}
	}
	for _, cs := range []string{"ascii", "utf8", "utf8mb3", "utf8mb4", "UTF8MB4"} {
		c := strCol("code")
		c.CharacterSet = cs
		tb := keyTable("t", []CatalogColumn{c}, strCol("note"))
		if _, err := resolveRules(t, keyCatalog(tb), keyRules("t", "code"), shapeSaltOf(t, shapeSalt)); err != nil {
			t.Errorf("%s: %v", cs, err)
		}
	}
}

// A generated column of the key is not in the rows, so they cannot be sorted by it.
func TestReorderRefusesAGeneratedKeyColumn(t *testing.T) {
	g := strCol("g")
	g.Generated = true
	tb := keyTable("t", []CatalogColumn{strCol("code"), g})
	_, err := resolveRules(t, keyCatalog(tb), keyRules("t", "code"), shapeSaltOf(t, shapeSalt))
	if err == nil || !strings.Contains(err.Error(), "generated") {
		t.Fatalf("err = %v", err)
	}
}

// An index that indexes a prefix of a column cannot be checked for collisions,
// the primary key included.
func TestPrimaryKeyWithAPrefixIsRefused(t *testing.T) {
	tb := keyTable("t", []CatalogColumn{strCol("code")}, strCol("note"))
	tb.Indexes[0].PrefixColumns = []string{"code"}
	_, err := resolveRules(t, keyCatalog(tb), keyRules("t", "code"), shapeSaltOf(t, shapeSalt))
	if err == nil || !strings.Contains(err.Error(), "prefix") {
		t.Fatalf("err = %v", err)
	}
}

// A primary key that a foreign key references can be transformed when every child
// column has the same rule; a child column that is part of its own primary key
// too.
func TestForeignKeyToATransformedPrimaryKey(t *testing.T) {
	parent := keyTable("parent", []CatalogColumn{strCol("id")})
	child := keyTable("child", []CatalogColumn{strCol("pid"), intCol("seq", "int")}, strCol("note"))
	child.ForeignKeys = []CatalogFK{{Name: "fk_p", Columns: []string{"pid"}, RefDB: "shop", RefTable: "parent", RefColumns: []string{"id"}}}
	cat := keyCatalog(parent, child)
	salt := shapeSaltOf(t, shapeSalt)
	cases := []struct {
		name, rules, want string
	}{
		{"same rule", fkRules(hks("parent", "id", "d"), hks("child", "pid", "d")), ""},
		{"another domain", fkRules(hks("parent", "id", "d"), hks("child", "pid", "e")), `foreign key "fk_p"`},
		{"parent only", fkRules(hks("parent", "id", "d")), "referenced by a foreign key of table shop.child"},
		{"child only", fkRules(hks("child", "pid", "d")), `foreign key "fk_p"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := resolveRules(t, cat, c.rules, salt)
			if c.want == "" {
				if err != nil {
					t.Fatalf("Resolve: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}
