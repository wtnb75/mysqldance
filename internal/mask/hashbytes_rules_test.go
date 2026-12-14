package mask

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// bytesFKCatalog has a parent with a VARBINARY code and a child that references it.
func bytesFKCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "parent",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("code", "VARBINARY", "varbinary(16)", "varbinary", "", false),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_code", Unique: true, Columns: []string{"code"}},
		},
	}, {
		Name: "child",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("pcode", "VARBINARY", "varbinary(16)", "varbinary", "", true),
		},
		OrderBy:     []string{"id"},
		Indexes:     []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
		ForeignKeys: []CatalogFK{{Name: "fk_code", Columns: []string{"pcode"}, RefDB: "shop", RefTable: "parent", RefColumns: []string{"code"}}},
	}}}}
}

func hb(table, column, domain string) string {
	s := "  shop." + table + "." + column + ":\n    use: hash_bytes\n"
	if domain != "" {
		s += "    domain: " + domain + "\n"
	}
	return s
}

func TestHashBytesDomainChangesTheKey(t *testing.T) {
	salt := shapeSaltOf(t, bytesSalt)
	base := DeriveDomainKey(*salt, "hash_bytes", 1, "")
	if !bytes.Equal(base, DeriveKey(*salt, "hash_bytes", 1)) {
		t.Error("an empty domain must give the key of DeriveKey")
	}
	a := DeriveDomainKey(*salt, "hash_bytes", 1, "files")
	if bytes.Equal(a, base) || bytes.Equal(a, DeriveDomainKey(*salt, "hash_bytes", 1, "other")) {
		t.Error("a domain does not change the key")
	}
	// The output of the transform follows the key.
	build := func(key []byte) []byte {
		f, err := buildHashBytes(BuildContext{Key: key})
		if err != nil {
			t.Fatal(err)
		}
		out, err := f(Input{Value: sqlvalue.NewValue("BLOB", []byte("some bytes"), false)})
		if err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	if bytes.Equal(build(base), build(a)) {
		t.Error("a domain gives the same output as none")
	}
	if !bytes.Equal(build(a), build(DeriveDomainKey(*salt, "hash_bytes", 1, "files"))) {
		t.Error("the same domain gives another output")
	}
	// A rule with a domain is accepted.
}

func TestHashBytesForeignKeys(t *testing.T) {
	salt := shapeSaltOf(t, bytesSalt)
	cases := []struct {
		name  string
		rules string
		want  string // "" means allowed
	}{
		{"both sides", fkRules(hb("parent", "code", ""), hb("child", "pcode", "")), ""},
		{"both sides, same domain", fkRules(hb("parent", "code", "c"), hb("child", "pcode", "c")), ""},
		{"different domain", fkRules(hb("parent", "code", "c"), hb("child", "pcode", "d")), `foreign key "fk_code"`},
		{"domain on one side", fkRules(hb("parent", "code", "c"), hb("child", "pcode", "")), `foreign key "fk_code"`},
		{"child only", fkRules(hb("child", "pcode", "")), `foreign key "fk_code"`},
		{"parent only", fkRules(hb("parent", "code", "")), "referenced by a foreign key of table shop.child"},
		{"parent has another transform", fkRules(hb("child", "pcode", ""), "  shop.parent.code:\n    use: fixed\n    value: x\n"), `foreign key "fk_code"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := resolveRules(t, bytesFKCatalog(), c.rules, salt)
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

// The plan lists the unique index of a hash_bytes column, so the dump compares
// the rows after the transform and stops at a collision.
func TestHashBytesUniqueIsChecked(t *testing.T) {
	plan, err := resolveRules(t, bytesFKCatalog(), fkRules(hb("parent", "code", ""), hb("child", "pcode", "")), shapeSaltOf(t, bytesSalt))
	if err != nil {
		t.Fatal(err)
	}
	cols := []sqlvalue.Column{{Name: "id", TypeName: "INT"}, {Name: "code", TypeName: "VARBINARY"}}
	checks, err := plan.Uniques("shop", "parent", cols)
	if err != nil {
		t.Fatal(err)
	}
	want := []UniqueCheck{{Index: "uq_code", Columns: []string{"code"}, Positions: []int{1}, Fold: []bool{false}}}
	if !reflect.DeepEqual(checks, want) {
		t.Errorf("checks = %+v\nwant     %+v", checks, want)
	}
}

func TestHashBytesIsRefusedUnderPaths(t *testing.T) {
	rules := pathRules("doc", "$.a", "use: hash_bytes")
	_, err := resolveRules(t, docsCatalog(), rules, shapeSaltOf(t, bytesSalt))
	if err == nil {
		t.Fatal("hash_bytes under paths was accepted")
	}
	if strings.Contains(err.Error(), bytesSalt) {
		t.Errorf("the error carries the salt: %v", err)
	}
}
