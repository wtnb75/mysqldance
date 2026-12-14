package mask

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

const idSalt = "0123456789abcdef-id-salt-01"

func idCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "ids",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("u36", "CHAR", "char(36)", "char", "ascii", true),
			col("u32", "CHAR", "char(32)", "char", "ascii", true),
			col("ub", "BINARY", "binary(16)", "binary", "", true),
			col("l26", "CHAR", "char(26)", "char", "ascii", true),
			col("c20", "CHAR", "char(20)", "char", "ascii", true),
			col("b8", "BINARY", "binary(8)", "binary", "", true),
			col("vb", "VARBINARY", "varbinary(16)", "varbinary", "", true),
			col("v36", "VARCHAR", "varchar(36)", "varchar", "ascii", true),
			col("j", "JSON", "json", "json", "", true),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_ub", Unique: true, Columns: []string{"ub"}},
		},
	}}}}
}

func idRules(column, use string, extra ...string) string {
	var s strings.Builder
	s.WriteString("version: 1\nrules:\n  shop.ids." + column + ":\n    use: " + use + "\n")
	for _, e := range extra {
		s.WriteString("    " + e + "\n")
	}
	return s.String()
}

// idRunner returns a function that masks one value of the column of idCatalog.
func idRunner(t *testing.T, salt, column, use string, extra ...string) func(sqlvalue.Value) (sqlvalue.Value, error) {
	t.Helper()
	plan, err := resolveRules(t, idCatalog(), idRules(column, use, extra...), shapeSaltOf(t, salt))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var cols []sqlvalue.Column
	idx := -1
	for i, c := range idCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == column {
			idx = i
		}
	}
	fn, err := plan.Table("shop", "ids", cols)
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

func txt(typeName, s string) sqlvalue.Value { return sqlvalue.NewValue(typeName, []byte(s), false) }

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The UUIDs of the tests: v1 (time first), v4 and v7 (the Unix time in ms first).
var uuidSamples = []struct{ name, text string }{
	{"v1", "c232ab00-9414-11ec-b3c8-9f6bdeced846"},
	{"v4", "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
	{"v7", "017f22e2-79b0-7cc3-98c4-dc0c0c07398f"},
}

func TestUUIDIsRegistered(t *testing.T) {
	for _, n := range []string{"hash_uuid", "hash_ulid"} {
		tr, ok := DefaultRegistry().Lookup(n)
		if !ok {
			t.Fatalf("%s is not registered", n)
		}
		if tr.Version != 1 || !tr.NeedsSalt || !tr.BreaksKeys || !tr.UniqueChecked || tr.BuildLeaf != nil {
			t.Errorf("%s = %+v", n, tr)
		}
	}
}

func TestHashUUIDKeepsFormVersionVariant(t *testing.T) {
	f := idRunner(t, idSalt, "u36", "hash_uuid")
	for _, s := range uuidSamples {
		for _, upper := range []bool{false, true} {
			in := s.text
			if upper {
				in = strings.ToUpper(in)
			}
			out, err := f(txt("CHAR", in))
			if err != nil {
				t.Fatalf("%s: %v", s.name, err)
			}
			got := string(out.Bytes())
			if len(got) != 36 || got[8] != '-' || got[13] != '-' || got[18] != '-' || got[23] != '-' {
				t.Fatalf("%s: form lost: %q", s.name, got)
			}
			if got[14] != in[14] {
				t.Errorf("%s: version %c became %c", s.name, in[14], got[14])
			}
			if (hexVal(got[19])&0xC)>>2 != (hexVal(in[19])&0xC)>>2 {
				t.Errorf("%s: variant bits changed (%c to %c)", s.name, in[19], got[19])
			}
			if upper != (got == strings.ToUpper(got)) || (!upper && got != strings.ToLower(got)) {
				t.Errorf("%s: case not kept: %q", s.name, got)
			}
			if strings.EqualFold(got, in) {
				t.Errorf("%s: value not replaced", s.name)
			}
			again, _ := f(txt("CHAR", in))
			if !bytes.Equal(again.Bytes(), out.Bytes()) {
				t.Errorf("%s: not deterministic", s.name)
			}
		}
	}
}

func hexVal(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

// The time of a v1 and a v7 UUID does not survive: the leading time field and the
// rest differ from the original.
func TestHashUUIDReplacesTime(t *testing.T) {
	f := idRunner(t, idSalt, "u36", "hash_uuid")
	for _, name := range []string{"v1", "v7"} {
		var in string
		for _, s := range uuidSamples {
			if s.name == name {
				in = s.text
			}
		}
		out, err := f(txt("CHAR", in))
		if err != nil {
			t.Fatal(err)
		}
		got := string(out.Bytes())
		if got[:8] == in[:8] || got[9:13] == in[9:13] {
			t.Errorf("%s: the time field is kept: %q", name, got)
		}
	}
}

func TestHashUUIDOneUUIDOneOutputInEveryForm(t *testing.T) {
	a := idRunner(t, idSalt, "u36", "hash_uuid")
	b := idRunner(t, idSalt, "u32", "hash_uuid")
	c := idRunner(t, idSalt, "ub", "hash_uuid")
	in := "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	o36, err := a(txt("CHAR", in))
	if err != nil {
		t.Fatal(err)
	}
	o32, err := b(txt("CHAR", strings.ReplaceAll(in, "-", "")))
	if err != nil {
		t.Fatal(err)
	}
	ob, err := c(txt("BINARY", string(mustHex(t, in))))
	if err != nil {
		t.Fatal(err)
	}
	if string(o32.Bytes()) != strings.ReplaceAll(string(o36.Bytes()), "-", "") {
		t.Errorf("CHAR(32) %q differs from CHAR(36) %q", o32.Bytes(), o36.Bytes())
	}
	if hex.EncodeToString(ob.Bytes()) != strings.ReplaceAll(string(o36.Bytes()), "-", "") {
		t.Errorf("BINARY(16) %x differs from CHAR(36) %q", ob.Bytes(), o36.Bytes())
	}
	if ob.Type() != "BINARY" {
		t.Errorf("type = %s", ob.Type())
	}
	// Upper case is the same UUID with upper case letters.
	up, _ := a(txt("CHAR", strings.ToUpper(in)))
	if string(up.Bytes()) != strings.ToUpper(string(o36.Bytes())) {
		t.Errorf("upper case input: %q", up.Bytes())
	}
	// Another salt, another output.
	other := idRunner(t, idSalt+"x", "u36", "hash_uuid")
	o2, _ := other(txt("CHAR", in))
	if bytes.Equal(o2.Bytes(), o36.Bytes()) {
		t.Error("another salt gave the same output")
	}
}

func TestHashUUIDBinaryKeepsVersionAndVariantBits(t *testing.T) {
	f := idRunner(t, idSalt, "ub", "hash_uuid")
	for _, s := range uuidSamples {
		in := mustHex(t, s.text)
		out, err := f(txt("BINARY", string(in)))
		if err != nil {
			t.Fatal(err)
		}
		o := out.Bytes()
		if len(o) != 16 || o[6]>>4 != in[6]>>4 || o[8]>>6 != in[8]>>6 {
			t.Errorf("%s: %x -> %x", s.name, in, o)
		}
		if bytes.Equal(o[:6], in[:6]) {
			t.Errorf("%s: the leading 48 bits are kept", s.name)
		}
	}
}

func TestHashUUIDNullAndEmpty(t *testing.T) {
	for _, c := range []string{"u36", "u32", "ub"} {
		f := idRunner(t, idSalt, c, "hash_uuid")
		out, err := f(sqlvalue.NewValue("CHAR", nil, true))
		if err != nil || !out.IsNull() {
			t.Errorf("%s: NULL gave %v, %v", c, out, err)
		}
		out, err = f(txt("CHAR", ""))
		if err != nil || out.IsNull() || len(out.Bytes()) != 0 {
			t.Errorf("%s: empty gave %v, %v", c, out, err)
		}
	}
	g := idRunner(t, idSalt, "l26", "hash_ulid")
	if out, err := g(sqlvalue.NewValue("CHAR", nil, true)); err != nil || !out.IsNull() {
		t.Errorf("ulid NULL gave %v, %v", out, err)
	}
	if out, err := g(txt("CHAR", "")); err != nil || len(out.Bytes()) != 0 {
		t.Errorf("ulid empty gave %v, %v", out, err)
	}
}

// A value that is not a UUID stops the dump with an error that names the column and
// holds no part of the value.
func TestHashUUIDRefusesOtherValues(t *testing.T) {
	const secret = "SECRETVALUE"
	f36 := idRunner(t, idSalt, "u36", "hash_uuid")
	f32 := idRunner(t, idSalt, "u32", "hash_uuid")
	fb := idRunner(t, idSalt, "ub", "hash_uuid")
	cases := []struct {
		name string
		f    func(sqlvalue.Value) (sqlvalue.Value, error)
		v    sqlvalue.Value
	}{
		{"short", f36, txt("CHAR", "f47ac10b-58cc-4372-a567-0e02b2c3d4")},
		{"no hyphens in CHAR(36)", f36, txt("CHAR", "f47ac10b058cc043720a5670e02b2c3d479")},
		{"not hex", f36, txt("CHAR", "g47ac10b-58cc-4372-a567-0e02b2c3d479")},
		{"bad variant", f36, txt("CHAR", "f47ac10b-58cc-4372-c567-0e02b2c3d479")},
		{"nil uuid", f36, txt("CHAR", "00000000-0000-0000-0000-000000000000")},
		{"mixed case", f36, txt("CHAR", "F47ac10b-58cc-4372-a567-0e02b2c3d479")},
		{"hyphens in CHAR(32)", f32, txt("CHAR", "f47ac10b-58cc-4372-a567-0e02b2c3d479")},
		{"secret in CHAR(32)", f32, txt("CHAR", secret)},
		{"secret in CHAR(36)", f36, txt("CHAR", secret)},
		{"short binary", fb, txt("BINARY", secret)},
		{"binary variant", fb, txt("BINARY", string(mustHex(t, "f47ac10b-58cc-4372-0567-0e02b2c3d479")))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := c.f(c.v)
			if err == nil {
				t.Fatal("accepted")
			}
			msg := err.Error()
			if !strings.Contains(msg, "u36") && !strings.Contains(msg, "u32") && !strings.Contains(msg, "ub") {
				t.Errorf("the error does not name the column: %v", err)
			}
			if strings.Contains(msg, secret) || strings.Contains(msg, "f47ac10b") || strings.Contains(strings.ToLower(msg), idSalt) {
				t.Errorf("the error holds a value: %v", err)
			}
		})
	}
}

func TestHashIDTypesAreChecked(t *testing.T) {
	salt := shapeSaltOf(t, idSalt)
	ok := map[string][]string{
		"hash_uuid": {"u36", "u32", "ub"},
		"hash_ulid": {"l26", "ub"},
	}
	for use, cols := range ok {
		for _, c := range cols {
			if _, err := resolveRules(t, idCatalog(), idRules(c, use), salt); err != nil {
				t.Errorf("%s on %s: %v", use, c, err)
			}
		}
	}
	bad := map[string][]string{
		"hash_uuid": {"l26", "c20", "b8", "vb", "v36", "j", "id"},
		"hash_ulid": {"u36", "u32", "c20", "b8", "vb", "v36", "j", "id"},
	}
	for use, cols := range bad {
		for _, c := range cols {
			_, err := resolveRules(t, idCatalog(), idRules(c, use), salt)
			if err == nil {
				t.Errorf("%s on %s was accepted", use, c)
			} else if strings.Contains(err.Error(), idSalt) {
				t.Errorf("the error carries the salt: %v", err)
			}
		}
	}
}

func TestHashIDNeedsSalt(t *testing.T) {
	for _, use := range []string{"hash_uuid", "hash_ulid"} {
		col := "u36"
		if use == "hash_ulid" {
			col = "l26"
		}
		_, err := resolveRules(t, idCatalog(), idRules(col, use), nil)
		if err == nil || !strings.Contains(err.Error(), "needs a salt") {
			t.Errorf("%s: err = %v", use, err)
		}
	}
}

func TestHashIDIsRefusedUnderPaths(t *testing.T) {
	for _, use := range []string{"hash_uuid", "hash_ulid"} {
		rules := pathRules("doc", "$.a", "use: "+use)
		_, err := resolveRules(t, docsCatalog(), rules, shapeSaltOf(t, idSalt))
		if err == nil {
			t.Fatalf("%s under paths was accepted", use)
		}
		if strings.Contains(err.Error(), idSalt) {
			t.Errorf("the error carries the salt: %v", err)
		}
	}
}

// A ULID: the time is the first 48 bits (the first ten characters).
const ulidSample = "01ARZ3NDEKTSV4RRFFQ69G5FAV"

func TestHashULIDText(t *testing.T) {
	f := idRunner(t, idSalt, "l26", "hash_ulid")
	out, err := f(txt("CHAR", ulidSample))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out.Bytes())
	if len(got) != 26 || got[0] > '7' || strings.Trim(got, crockford) != "" {
		t.Fatalf("not a ULID: %q", got)
	}
	if got[:10] == ulidSample[:10] || got[10:] == ulidSample[10:] {
		t.Errorf("not replaced: %q", got)
	}
	again, _ := f(txt("CHAR", ulidSample))
	if again := string(again.Bytes()); again != got {
		t.Errorf("not deterministic: %q and %q", again, got)
	}
	lower, err := f(txt("CHAR", strings.ToLower(ulidSample)))
	if err != nil {
		t.Fatal(err)
	}
	if string(lower.Bytes()) != strings.ToLower(got) {
		t.Errorf("lower case input gave %q, want %q", lower.Bytes(), strings.ToLower(got))
	}
}

func TestHashULIDKeepTime(t *testing.T) {
	keep := idRunner(t, idSalt, "l26", "hash_ulid", "keep_time: true")
	drop := idRunner(t, idSalt, "l26", "hash_ulid", "keep_time: false")
	dflt := idRunner(t, idSalt, "l26", "hash_ulid")
	k, err := keep(txt("CHAR", ulidSample))
	if err != nil {
		t.Fatal(err)
	}
	d, _ := drop(txt("CHAR", ulidSample))
	df, _ := dflt(txt("CHAR", ulidSample))
	if got := string(k.Bytes()); got[:10] != ulidSample[:10] || got[10:] == ulidSample[10:] {
		t.Errorf("keep_time: true gave %q", got)
	}
	if string(d.Bytes())[:10] == ulidSample[:10] {
		t.Errorf("keep_time: false kept the time: %q", d.Bytes())
	}
	if !bytes.Equal(d.Bytes(), df.Bytes()) {
		t.Error("the default is not keep_time: false")
	}
	// The order of two ULIDs of different times is kept with keep_time.
	a, _ := keep(txt("CHAR", "01ARZ3NDEK"+ulidSample[10:]))
	b, _ := keep(txt("CHAR", "01ARZ3NDEM"+ulidSample[10:]))
	if string(a.Bytes()) >= string(b.Bytes()) {
		t.Errorf("the time order is lost: %q, %q", a.Bytes(), b.Bytes())
	}
}

func TestHashULIDBinary(t *testing.T) {
	in := mustHex(t, "01-86-4B-0F-0A-5E-C5-D2-8D-31-60-30-7B-9E-6F-11")
	keep := idRunner(t, idSalt, "ub", "hash_ulid", "keep_time: true")
	drop := idRunner(t, idSalt, "ub", "hash_ulid")
	k, err := keep(txt("BINARY", string(in)))
	if err != nil {
		t.Fatal(err)
	}
	d, err := drop(txt("BINARY", string(in)))
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Bytes()) != 16 || !bytes.Equal(k.Bytes()[:6], in[:6]) || bytes.Equal(k.Bytes()[6:], in[6:]) {
		t.Errorf("keep_time: true: %x -> %x", in, k.Bytes())
	}
	if len(d.Bytes()) != 16 || bytes.Equal(d.Bytes()[:6], in[:6]) {
		t.Errorf("keep_time: false: %x -> %x", in, d.Bytes())
	}
	// The text and the binary form of one ULID give the same output.
	txtF := idRunner(t, idSalt, "l26", "hash_ulid")
	o, _ := txtF(txt("CHAR", ulidSample))
	raw := ulidBytes(t, ulidSample)
	ob, err := drop(txt("BINARY", string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var back [16]byte
	copy(back[:], ob.Bytes())
	if got := string(appendULIDText(nil, back, true)); got != string(o.Bytes()) {
		t.Errorf("binary form gave %q, text form %q", got, o.Bytes())
	}
}

func ulidBytes(t *testing.T, s string) []byte {
	t.Helper()
	raw, _, err := parseULIDText([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return raw[:]
}

func TestULIDTextRoundTrip(t *testing.T) {
	for _, s := range []string{ulidSample, "00000000000000000000000000", "7ZZZZZZZZZZZZZZZZZZZZZZZZZ", "01BX5ZZKBKACTAV9WEVGEMMVRY"} {
		raw, upper, err := parseULIDText([]byte(s))
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		if got := string(appendULIDText(nil, raw, upper)); got != s {
			t.Errorf("%s round-trips to %s", s, got)
		}
	}
	// 01ARZ3NDEK is 1469922850259 ms.
	raw, _, _ := parseULIDText([]byte(ulidSample))
	var ms uint64
	for _, b := range raw[:6] {
		ms = ms<<8 | uint64(b)
	}
	if ms != 1469922850259 {
		t.Errorf("time = %d", ms)
	}
}

func TestHashULIDRefusesOtherValues(t *testing.T) {
	const secret = "SECRETVALUE"
	f := idRunner(t, idSalt, "l26", "hash_ulid")
	fb := idRunner(t, idSalt, "ub", "hash_ulid")
	for name, v := range map[string]string{
		"short":          ulidSample[:25],
		"first above 7":  "8" + ulidSample[1:],
		"letter U":       "01ARZ3NDEKTSV4RRFFQ69G5FAU",
		"letter I":       "01ARZ3NDEKTSV4RRFFQ69G5FAI",
		"hyphen":         "01ARZ3NDEKTSV4RRFFQ69G-FAV",
		"mixed case":     "01ARZ3NDEKtSV4RRFFQ69G5FAV",
		"secret literal": secret,
	} {
		_, err := f(txt("CHAR", v))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !strings.Contains(err.Error(), "l26") || strings.Contains(err.Error(), v) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	if _, err := fb(txt("BINARY", secret)); err == nil || !strings.Contains(err.Error(), "ub") {
		t.Errorf("short binary: %v", err)
	}
}

func TestHashULIDKeepTimeMustBeBool(t *testing.T) {
	for _, v := range []string{"yes", "1", "\"true\""} {
		_, err := Parse([]byte(idRules("l26", "hash_ulid", "keep_time: "+v)), DefaultRegistry())
		if err == nil {
			t.Errorf("keep_time: %s was accepted", v)
		}
	}
}

func idFKCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "parent",
		Columns: []CatalogColumn{
			col("id", "BINARY", "binary(16)", "binary", "", false),
			col("u", "CHAR", "char(36)", "char", "ascii", false),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_u", Unique: true, Columns: []string{"u"}},
		},
	}, {
		Name: "child",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("pu", "CHAR", "char(36)", "char", "ascii", true),
		},
		OrderBy:     []string{"id"},
		Indexes:     []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
		ForeignKeys: []CatalogFK{{Name: "fk_u", Columns: []string{"pu"}, RefDB: "shop", RefTable: "parent", RefColumns: []string{"u"}}},
	}}}}
}

func idr(table, column, use string, extra ...string) string {
	var s strings.Builder
	s.WriteString("  shop." + table + "." + column + ":\n    use: " + use + "\n")
	for _, e := range extra {
		s.WriteString("    " + e + "\n")
	}
	return s.String()
}

func TestHashUUIDForeignKeys(t *testing.T) {
	salt := shapeSaltOf(t, idSalt)
	cases := []struct {
		name  string
		rules string
		want  string // "" means allowed
	}{
		{"both sides", fkRules(idr("parent", "u", "hash_uuid"), idr("child", "pu", "hash_uuid")), ""},
		{"both sides, same domain", fkRules(idr("parent", "u", "hash_uuid", "domain: d"), idr("child", "pu", "hash_uuid", "domain: d")), ""},
		{"different domain", fkRules(idr("parent", "u", "hash_uuid", "domain: d"), idr("child", "pu", "hash_uuid", "domain: e")), `foreign key "fk_u"`},
		{"child only", fkRules(idr("child", "pu", "hash_uuid")), `foreign key "fk_u"`},
		{"parent only", fkRules(idr("parent", "u", "hash_uuid")), "referenced by a foreign key of table shop.child"},
		{"parent has another transform", fkRules(idr("child", "pu", "hash_uuid"), idr("parent", "u", "hash_keep_shape")), `foreign key "fk_u"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := resolveRules(t, idFKCatalog(), c.rules, salt)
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

func TestHashULIDForeignKeyNeedsTheSameArguments(t *testing.T) {
	cat := idFKCatalog()
	for _, tbl := range cat.Databases["shop"] {
		for i := range tbl.Columns {
			if tbl.Columns[i].Name == "u" || tbl.Columns[i].Name == "pu" {
				tbl.Columns[i] = col(tbl.Columns[i].Name, "CHAR", "char(26)", "char", "ascii", tbl.Columns[i].Nullable)
			}
		}
	}
	salt := shapeSaltOf(t, idSalt)
	if _, err := resolveRules(t, cat, fkRules(idr("parent", "u", "hash_ulid", "keep_time: true"), idr("child", "pu", "hash_ulid", "keep_time: true")), salt); err != nil {
		t.Errorf("same arguments: %v", err)
	}
	_, err := resolveRules(t, cat, fkRules(idr("parent", "u", "hash_ulid", "keep_time: true"), idr("child", "pu", "hash_ulid")), salt)
	if err == nil || !strings.Contains(err.Error(), `foreign key "fk_u"`) {
		t.Errorf("another argument: %v", err)
	}
}

// The unique index of a hash_uuid column is compared after the transform, and the
// binary column is refused as the ordering key, as for hash_bytes.
func TestHashUUIDUniqueIsCheckedAndBinaryKeyIsRefused(t *testing.T) {
	plan, err := resolveRules(t, idCatalog(), idRules("ub", "hash_uuid"), shapeSaltOf(t, idSalt))
	if err != nil {
		t.Fatal(err)
	}
	var cols []sqlvalue.Column
	pos := 0
	for i, c := range idCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == "ub" {
			pos = i
		}
	}
	checks, err := plan.Uniques("shop", "ids", cols)
	if err != nil {
		t.Fatal(err)
	}
	want := []UniqueCheck{{Index: "uq_ub", Columns: []string{"ub"}, Positions: []int{pos}, Fold: []bool{false}}}
	if !reflect.DeepEqual(checks, want) {
		t.Errorf("checks = %+v\nwant     %+v", checks, want)
	}

	// As the primary key: the rows would be sorted by a binary key.
	cat := Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name:    "ids",
		Columns: []CatalogColumn{col("ub", "BINARY", "binary(16)", "binary", "", false)},
		OrderBy: []string{"ub"},
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"ub"}}},
	}}}}
	_, err = resolveRules(t, cat, idRules("ub", "hash_uuid"), shapeSaltOf(t, idSalt))
	if err == nil || !strings.Contains(err.Error(), "cannot sort") {
		t.Errorf("binary ordering key: err = %v", err)
	}
}
