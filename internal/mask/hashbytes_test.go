package mask

import (
	"bytes"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

const bytesSalt = "0123456789abcdef-bytes-salt"

func bytesCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "files",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("bin", "BINARY", "binary(16)", "binary", "", true),
			col("vbin", "VARBINARY", "varbinary(64)", "varbinary", "", true),
			col("tb", "TINYBLOB", "tinyblob", "tinyblob", "", true),
			col("b", "BLOB", "blob", "blob", "", true),
			col("mb", "MEDIUMBLOB", "mediumblob", "mediumblob", "", true),
			col("lb", "LONGBLOB", "longblob", "longblob", "", true),
			col("bits", "BIT", "bit(8)", "bit", "", true),
			col("j", "JSON", "json", "json", "", true),
			col("s", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", true),
			col("g", "GEOMETRY", "geometry", "geometry", "", true),
			col("n", "INT", "int", "int", "", true),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_vbin", Unique: true, Columns: []string{"vbin"}},
		},
	}}}}
}

func bytesRules(columns ...string) string {
	var b strings.Builder
	b.WriteString("version: 1\nrules:\n")
	for _, c := range columns {
		b.WriteString("  shop.files." + c + ":\n    use: hash_bytes\n")
	}
	return b.String()
}

// bytesRunner returns a function that masks one value of the column.
func bytesRunner(t *testing.T, salt, column string) func(sqlvalue.Value) (sqlvalue.Value, error) {
	t.Helper()
	plan, err := resolveRules(t, bytesCatalog(), bytesRules(column), shapeSaltOf(t, salt))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var cols []sqlvalue.Column
	idx := -1
	for i, c := range bytesCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == column {
			idx = i
		}
	}
	fn, err := plan.Table("shop", "files", cols)
	if err != nil {
		t.Fatal(err)
	}
	return func(v sqlvalue.Value) (sqlvalue.Value, error) {
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
		}
		row[idx] = v
		if err := fn(row); err != nil {
			return sqlvalue.Value{}, err
		}
		return row[idx], nil
	}
}

func TestHashBytesIsRegistered(t *testing.T) {
	tr, ok := DefaultRegistry().Lookup("hash_bytes")
	if !ok {
		t.Fatal("hash_bytes is not registered")
	}
	if tr.Version != 1 || !tr.NeedsSalt || !tr.BreaksKeys || len(tr.Args) != 0 {
		t.Errorf("transform = %+v", tr)
	}
}

func TestHashBytesTypes(t *testing.T) {
	salt := shapeSaltOf(t, bytesSalt)
	for _, c := range []string{"bin", "vbin", "tb", "b", "mb", "lb"} {
		if _, err := resolveRules(t, bytesCatalog(), bytesRules(c), salt); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
	for _, c := range []string{"bits", "j", "s", "g", "n"} {
		_, err := resolveRules(t, bytesCatalog(), bytesRules(c), salt)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "does not apply") {
			t.Errorf("%s: err = %v, want a type error", c, err)
		}
	}
}

func TestHashBytesNeedsSalt(t *testing.T) {
	_, err := resolveRules(t, bytesCatalog(), bytesRules("b"), nil)
	if err == nil || !strings.Contains(err.Error(), "needs a salt") {
		t.Fatalf("err = %v", err)
	}
}

func TestHashBytesKeepsLengthAndIsDeterministic(t *testing.T) {
	a := bytesRunner(t, bytesSalt, "b")
	b := bytesRunner(t, bytesSalt, "b")
	other := bytesRunner(t, bytesSalt+"x", "b")
	for _, n := range []int{1, 2, 31, 32, 33, 64, 100, 1000, 70000} {
		in := bytes.Repeat([]byte{0x00, 0xff, 0x80, 0x7f, 0x41}, n/5+1)[:n]
		x, err := a(sqlvalue.NewValue("BLOB", in, false))
		if err != nil {
			t.Fatal(err)
		}
		if len(x.Bytes()) != n {
			t.Errorf("n=%d: length %d", n, len(x.Bytes()))
		}
		if x.Type() != "BLOB" || x.IsNull() {
			t.Errorf("n=%d: type %q null %v", n, x.Type(), x.IsNull())
		}
		if bytes.Equal(x.Bytes(), in) {
			t.Errorf("n=%d: value unchanged", n)
		}
		y, _ := b(sqlvalue.NewValue("BLOB", in, false))
		if !bytes.Equal(x.Bytes(), y.Bytes()) {
			t.Errorf("n=%d: two runs differ", n)
		}
		z, _ := other(sqlvalue.NewValue("BLOB", in, false))
		if bytes.Equal(x.Bytes(), z.Bytes()) {
			t.Errorf("n=%d: another salt gives the same value", n)
		}
	}
}

func TestHashBytesSameValueSameOutputInAnyColumn(t *testing.T) {
	in := []byte("the same bytes\x00\x01\x02")
	x, _ := bytesRunner(t, bytesSalt, "b")(sqlvalue.NewValue("BLOB", in, false))
	y, _ := bytesRunner(t, bytesSalt, "mb")(sqlvalue.NewValue("MEDIUMBLOB", in, false))
	if !bytes.Equal(x.Bytes(), y.Bytes()) {
		t.Error("the same value differs between columns")
	}
	// Two values give two outputs, and a prefix does not give a prefix.
	z, _ := bytesRunner(t, bytesSalt, "b")(sqlvalue.NewValue("BLOB", in[:5], false))
	if bytes.Equal(z.Bytes(), x.Bytes()[:5]) {
		t.Error("a shorter value gives the prefix of the longer one")
	}
}

func TestHashBytesVersionChangesTheValue(t *testing.T) {
	salt := shapeSaltOf(t, bytesSalt)
	col := Column{Name: "b", TypeName: "BLOB"}
	f1, err := buildHashBytes(BuildContext{Column: col, Key: DeriveKey(*salt, "hash_bytes", 1)})
	if err != nil {
		t.Fatal(err)
	}
	f2, err := buildHashBytes(BuildContext{Column: col, Key: DeriveKey(*salt, "hash_bytes", 2)})
	if err != nil {
		t.Fatal(err)
	}
	in := sqlvalue.NewValue("BLOB", []byte("abcdefgh"), false)
	x, _ := f1(Input{Value: in})
	y, _ := f2(Input{Value: in})
	if bytes.Equal(x.Bytes(), y.Bytes()) {
		t.Error("a new version gives the same value")
	}
}

func TestHashBytesNullAndEmpty(t *testing.T) {
	run := bytesRunner(t, bytesSalt, "b")
	n, err := run(sqlvalue.NewValue("BLOB", nil, true))
	if err != nil || !n.IsNull() {
		t.Errorf("NULL: %v %v", n, err)
	}
	e, err := run(sqlvalue.NewValue("BLOB", []byte{}, false))
	if err != nil || e.IsNull() || len(e.Bytes()) != 0 {
		t.Errorf("empty: %v %v", e, err)
	}
}

func TestHashBytesOutputDoesNotShowTheValue(t *testing.T) {
	secret := []byte("super-secret-bytes")
	out, err := bytesRunner(t, bytesSalt, "b")(sqlvalue.NewValue("BLOB", secret, false))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), secret) {
		t.Error("output holds the value")
	}
	// Errors of the build never carry a value or the salt.
	_, err = resolveRules(t, bytesCatalog(), bytesRules("s"), shapeSaltOf(t, bytesSalt))
	if err == nil || strings.Contains(err.Error(), bytesSalt) {
		t.Errorf("err = %v", err)
	}
}

func TestHashBytesKeyColumns(t *testing.T) {
	salt := shapeSaltOf(t, bytesSalt)
	// The ordering key cannot be sorted by binary values (checkSortable).
	cat := bytesCatalog()
	cat.Databases["shop"][0].OrderBy = []string{"bin"}
	if _, err := resolveRules(t, cat, bytesRules("bin"), salt); err == nil {
		t.Error("a binary ordering key was accepted")
	}
	// A unique index is checked for collisions by the dump, as for hash_keep_shape.
	if _, err := resolveRules(t, bytesCatalog(), bytesRules("vbin"), salt); err != nil {
		t.Errorf("unique index: %v", err)
	}
}
