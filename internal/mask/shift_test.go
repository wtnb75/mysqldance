package mask

import (
	"math/big"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

func shiftCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "items",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("ti", "TINYINT", "tinyint", "tinyint", "", true),
			col("tu", "UNSIGNED TINYINT", "tinyint unsigned", "tinyint", "", true),
			col("si", "SMALLINT", "smallint", "smallint", "", true),
			col("i", "INT", "int", "int", "", true),
			col("bu", "UNSIGNED BIGINT", "bigint unsigned", "bigint", "", true),
			col("d", "DECIMAL", "decimal(10,2)", "decimal", "", true),
			col("dw", "DECIMAL", "decimal(30,10)", "decimal", "", true),
			col("f", "FLOAT", "float", "float", "", true),
			col("db", "DOUBLE", "double", "double", "", true),
			col("s", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", true),
			col("dt", "DATETIME", "datetime", "datetime", "", true),
			col("code", "INT", "int", "int", "", true),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_code", Unique: true, Columns: []string{"code"}},
		},
	}}}}
}

func shiftSrc(column, extra string) string {
	return "version: 1\nrules:\n  shop.items." + column + ":\n    use: shift_number\n" + extra
}

// shiftResolve parses and resolves a rule; a parse error is returned, not fatal.
func shiftResolve(src string, salt *Salt) (*Plan, error) {
	reg := DefaultRegistry()
	r, err := Parse([]byte(src), reg)
	if err != nil {
		return nil, err
	}
	return r.Resolve(shiftCatalog(), reg, salt)
}

func shiftRunner(t *testing.T, saltText, column, percent string) func(string) (string, error) {
	t.Helper()
	plan, err := shiftResolve(shiftSrc(column, "    percent: "+percent+"\n"), shapeSaltOf(t, saltText))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var cols []sqlvalue.Column
	idx := -1
	var typeName string
	for i, c := range shiftCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == column {
			idx, typeName = i, c.TypeName
		}
	}
	fn, err := plan.Table("shop", "items", cols)
	if err != nil {
		t.Fatal(err)
	}
	return func(s string) (string, error) {
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
		}
		row[idx] = sqlvalue.NewValue(typeName, []byte(s), false)
		if err := fn(row); err != nil {
			return "", err
		}
		return string(row[idx].Bytes()), nil
	}
}

func TestShiftNumberIsRegistered(t *testing.T) {
	tr, ok := DefaultRegistry().Lookup("shift_number")
	if !ok {
		t.Fatal("shift_number is not registered")
	}
	if tr.Version != 1 || !tr.NeedsSalt || !tr.BreaksKeys || !tr.NoDomain {
		t.Errorf("transform = %+v", tr)
	}
	if len(tr.Args) != 1 || tr.Args[0].Name != "percent" || !tr.Args[0].Required || tr.Args[0].Kind != ArgScalar {
		t.Errorf("args = %+v", tr.Args)
	}
	if tr.BuildLeaf != nil {
		t.Error("shift_number must not be usable under a JSON path")
	}
}

func TestShiftNumberColumnTypes(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, c := range []string{"ti", "tu", "si", "i", "bu", "d", "dw", "f", "db"} {
		if _, err := shiftResolve(shiftSrc(c, "    percent: 10\n"), salt); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
	for _, c := range []string{"s", "dt"} {
		_, err := shiftResolve(shiftSrc(c, "    percent: 10\n"), salt)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "does not apply") {
			t.Errorf("%s: err = %v", c, err)
		}
	}
}

func TestShiftNumberArguments(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, p := range []string{"1", "0.5", "100", "12.5", "1e1"} {
		if _, err := shiftResolve(shiftSrc("i", "    percent: "+p+"\n"), salt); err != nil {
			t.Errorf("percent %s: %v", p, err)
		}
	}
	for _, p := range []string{"0", "-5", "100.01", "101", `"10"`, "true", "0.0"} {
		_, err := shiftResolve(shiftSrc("i", "    percent: "+p+"\n"), salt)
		if err == nil || !strings.Contains(err.Error(), "percent") {
			t.Errorf("percent %s: err = %v", p, err)
		}
	}
	if _, err := shiftResolve(shiftSrc("i", ""), salt); err == nil || !strings.Contains(err.Error(), "percent") {
		t.Errorf("no percent: err = %v", err)
	}
}

func TestShiftNumberNeedsSalt(t *testing.T) {
	_, err := shiftResolve(shiftSrc("i", "    percent: 10\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "needs a salt") {
		t.Fatalf("err = %v", err)
	}
}

func TestShiftNumberRefusesUnsupportedKeys(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, extra := range []string{"    domain: d\n", "    when: id > 1\n", "    on_null: keep\n", "    on_collision: error\n"} {
		_, err := shiftResolve(shiftSrc("i", "    percent: 10\n"+extra), salt)
		if err == nil {
			t.Errorf("%q: no error", extra)
		}
	}
}

func TestShiftNumberIsNotUsableUnderAPath(t *testing.T) {
	cat := Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name:    "docs",
		Columns: []CatalogColumn{col("id", "INT", "int", "int", "", false), col("j", "JSON", "json", "json", "", true)},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
	}}}}
	src := "version: 1\nrules:\n  shop.docs.j:\n    paths:\n      $.a:\n        use: shift_number\n        percent: 10\n"
	if _, err := resolveRules(t, cat, src, shapeSaltOf(t, shapeSalt)); err == nil {
		t.Fatal("shift_number under a JSON path was accepted")
	}
}

func TestShiftNumberIsDeterministic(t *testing.T) {
	a := shiftRunner(t, shapeSalt, "i", "10")
	b := shiftRunner(t, shapeSalt, "i", "10")
	other := shiftRunner(t, shapeSalt+"x", "i", "10")
	x, err := a("1000000")
	if err != nil {
		t.Fatal(err)
	}
	if y, _ := b("1000000"); x != y {
		t.Errorf("two runs differ: %q %q", x, y)
	}
	if y, _ := a("1000000"); x != y {
		t.Errorf("one run differs: %q %q", x, y)
	}
	if y, _ := other("1000000"); x == y {
		t.Errorf("another salt gives the same value %q", x)
	}
	// The same value gives the same output in another column (no domain).
	if y, _ := shiftRunner(t, shapeSalt, "code", "10")("1000000"); x != y {
		t.Errorf("another column gives %q, want %q", y, x)
	}
}

func TestShiftNumberKeyDependsOnVersion(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	if string(DeriveKey(*salt, "shift_number", 1)) == string(DeriveKey(*salt, "shift_number", 2)) {
		t.Fatal("Version is not part of the key")
	}
}

func ratOf(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("not a number: %q", s)
	}
	return r
}

// inRange checks |out - in| <= |in| * percent / 100.
func inRange(t *testing.T, in, out, percent string) {
	t.Helper()
	diff := new(big.Rat).Sub(ratOf(t, out), ratOf(t, in))
	diff.Abs(diff)
	limit := new(big.Rat).Mul(new(big.Rat).Abs(ratOf(t, in)), ratOf(t, percent))
	limit.Quo(limit, big.NewRat(100, 1))
	if diff.Cmp(limit) > 0 {
		t.Errorf("%s -> %s is farther than %s%%", in, out, percent)
	}
}

func TestShiftNumberStaysWithinPercent(t *testing.T) {
	cases := []struct{ column, percent string }{
		{"i", "10"}, {"i", "0.5"}, {"i", "100"}, {"d", "5"}, {"dw", "20"}, {"si", "50"}, {"bu", "1"},
	}
	inputs := map[string][]string{
		"i":  {"1", "2", "3", "7", "100", "-1", "-7", "-100", "123456", "-98765", "2000000000"},
		"si": {"1", "9", "-9", "300", "-300", "10000"},
		"bu": {"1", "3", "18446744073709551", "1000000"},
		"d":  {"0.01", "-0.01", "1.23", "-1.23", "12345.67", "-99999.99"},
		"dw": {"12345678901234567890.1234567891", "-0.0000000001", "1.5000000000"},
	}
	moved := 0
	total := 0
	for _, c := range cases {
		run := shiftRunner(t, shapeSalt, c.column, c.percent)
		for _, in := range inputs[c.column] {
			out, err := run(in)
			if err != nil {
				// A result past the range of the type is an error by design.
				if !strings.Contains(err.Error(), "out of the range") {
					t.Errorf("%s %s: %v", c.column, in, err)
				}
				continue
			}
			inRange(t, in, out, c.percent)
			if strings.HasPrefix(in, "-") != strings.HasPrefix(out, "-") && ratOf(t, out).Sign() != 0 {
				t.Errorf("%s: the sign changed: %s -> %s", in, in, out)
			}
			total++
			if out != in {
				moved++
			}
		}
	}
	if moved < total/2 {
		t.Errorf("only %d of %d values moved", moved, total)
	}
}

func TestShiftNumberIntegersStayIntegers(t *testing.T) {
	run := shiftRunner(t, shapeSalt, "i", "30")
	for _, in := range []string{"10", "999", "-5000", "123456789"} {
		out, err := run(in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(out, ".eE") {
			t.Errorf("%s -> %q is not an integer", in, out)
		}
	}
}

func TestShiftNumberDecimalKeepsItsScale(t *testing.T) {
	run := shiftRunner(t, shapeSalt, "d", "10")
	for _, in := range []string{"1.00", "123.45", "-0.50", "99999.99"} {
		out, err := run(in)
		if err != nil {
			if strings.Contains(err.Error(), "out of the range") {
				continue
			}
			t.Fatal(err)
		}
		if i := strings.IndexByte(out, '.'); i < 0 || len(out)-i-1 != 2 {
			t.Errorf("%s -> %q does not have 2 decimals", in, out)
		}
	}
	wide := shiftRunner(t, shapeSalt, "dw", "1")
	out, err := wide("12345678901234567890.1234567891")
	if err != nil {
		t.Fatal(err)
	}
	if i := strings.IndexByte(out, '.'); i < 0 || len(out)-i-1 != 10 {
		t.Errorf("%q does not have 10 decimals", out)
	}
	// 0.01 percent of a 30-digit number still has the digits a float64 cannot keep.
	if len(strings.TrimLeft(out, "-")) < 20 {
		t.Errorf("digits lost: %q", out)
	}
}

func TestShiftNumberZeroAndNull(t *testing.T) {
	for _, c := range []struct{ column, zero string }{{"i", "0"}, {"d", "0.00"}, {"db", "0"}, {"f", "0"}} {
		run := shiftRunner(t, shapeSalt, c.column, "50")
		if out, err := run(c.zero); err != nil || out != c.zero {
			t.Errorf("%s: %q -> %q, %v", c.column, c.zero, out, err)
		}
	}
	plan, err := shiftResolve(shiftSrc("i", "    percent: 50\n"), shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	var cols []sqlvalue.Column
	for _, c := range shiftCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
	}
	fn, err := plan.Table("shop", "items", cols)
	if err != nil {
		t.Fatal(err)
	}
	row := make([]sqlvalue.Value, len(cols))
	for i, c := range cols {
		row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
	}
	row[4] = sqlvalue.NewValue("INT", nil, true)
	if err := fn(row); err != nil {
		t.Fatal(err)
	}
	if !row[4].IsNull() {
		t.Error("NULL did not stay NULL")
	}
}

func TestShiftNumberOutOfRangeIsAnErrorWithoutTheValue(t *testing.T) {
	// 127 * (1 + r) is above 127 for about half of the salts, so look for one
	// that overflows with percent 100 on the maximum of each type.
	cases := []struct{ column, max string }{
		{"ti", "127"}, {"tu", "255"}, {"si", "32767"}, {"i", "2147483647"},
		{"bu", "18446744073709551615"}, {"d", "99999999.99"},
	}
	for _, c := range cases {
		failed := false
		for i := range 40 {
			run := shiftRunner(t, shapeSalt+string(rune('a'+i)), c.column, "100")
			out, err := run(c.max)
			if err == nil {
				// A result inside the type must be a valid number of it.
				if ratOf(t, out).Cmp(ratOf(t, c.max)) > 0 {
					t.Fatalf("%s: %s -> %s is past the maximum and was not refused", c.column, c.max, out)
				}
				continue
			}
			failed = true
			if !strings.Contains(err.Error(), "out of the range") {
				t.Errorf("%s: err = %v", c.column, err)
			}
			if strings.Contains(err.Error(), c.max) {
				t.Errorf("%s: the error holds the value: %v", c.column, err)
			}
		}
		if !failed {
			t.Errorf("%s: no salt in 40 overflowed", c.column)
		}
	}
}

func TestShiftNumberRefusesWhatIsNotANumber(t *testing.T) {
	run := shiftRunner(t, shapeSalt, "i", "10")
	_, err := run("secret-abc")
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the error holds the value: %v", err)
	}
}

func TestShiftNumberFloats(t *testing.T) {
	for _, column := range []string{"f", "db"} {
		run := shiftRunner(t, shapeSalt, column, "10")
		for _, in := range []string{"1.5", "-2.25", "1000000", "0.001", "1e20", "-3.5e-5"} {
			out, err := run(in)
			if err != nil {
				t.Errorf("%s %s: %v", column, in, err)
				continue
			}
			// A float rounds, so allow a relative error of 1e-6 on the limit.
			diff := new(big.Rat).Sub(ratOf(t, out), ratOf(t, in))
			diff.Abs(diff)
			limit := new(big.Rat).Mul(new(big.Rat).Abs(ratOf(t, in)), big.NewRat(10000001, 100000000))
			if diff.Cmp(limit) > 0 {
				t.Errorf("%s: %s -> %s is farther than 10%%", column, in, out)
			}
			if (strings.HasPrefix(in, "-")) != strings.HasPrefix(out, "-") {
				t.Errorf("%s: the sign changed: %s -> %s", column, in, out)
			}
		}
	}
	// A result that is not finite is an error: 3e38 * 1.1 is above the float32 maximum.
	failed := false
	for i := range 40 {
		run := shiftRunner(t, shapeSalt+string(rune('a'+i)), "f", "100")
		if _, err := run("3.4e38"); err != nil {
			failed = true
			if strings.Contains(err.Error(), "3.4e38") {
				t.Errorf("the error holds the value: %v", err)
			}
		}
	}
	if !failed {
		t.Error("no overflow of FLOAT was refused")
	}
}

func TestShiftNumberRoundingStaysInRange(t *testing.T) {
	// Small integers: a result that rounds past the limit is pulled back.
	for i := range 60 {
		run := shiftRunner(t, shapeSalt+string(rune('a'+i%26))+string(rune('a'+i/26)), "i", "40")
		for _, in := range []string{"1", "2", "3", "5", "-3"} {
			out, err := run(in)
			if err != nil {
				t.Fatal(err)
			}
			inRange(t, in, out, "40")
		}
	}
}

func TestShiftNumberKeyColumns(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	// The ordering key and a unique index are allowed (the dump checks collisions),
	// as for hash_keep_shape.
	for _, c := range []string{"id", "code"} {
		if _, err := shiftResolve(shiftSrc(c, "    percent: 10\n"), salt); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
}
