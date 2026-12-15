package mask

import (
	"strings"
	"testing"
	"unicode/utf8"

	"mysqldance/internal/sqlvalue"
)

func generalizeCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "people",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("born", "DATE", "date", "date", "", true),
			col("seen", "DATETIME", "datetime", "datetime", "", true),
			col("seen3", "DATETIME", "datetime(3)", "datetime", "", true),
			col("stamp", "TIMESTAMP", "timestamp", "timestamp", "", true),
			col("ti", "TINYINT", "tinyint", "tinyint", "", true),
			col("tu", "UNSIGNED TINYINT", "tinyint unsigned", "tinyint", "", true),
			col("i", "INT", "int", "int", "", true),
			col("bi", "BIGINT", "bigint", "bigint", "", true),
			col("d", "DECIMAL", "decimal(10,2)", "decimal", "", true),
			col("dw", "DECIMAL", "decimal(30,10)", "decimal", "", true),
			col("f", "DOUBLE", "double", "double", "", true),
			col("zip", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", true),
			col("short", "VARCHAR", "varchar(3)", "varchar", "utf8mb4", true),
			col("txt", "TEXT", "text", "text", "utf8mb4", true),
			col("l1", "VARCHAR", "varchar(20)", "varchar", "latin1", true),
			col("u3", "VARCHAR", "varchar(20)", "varchar", "utf8mb3", true),
			col("code", "INT", "int", "int", "", true),
			col("pdate", "DATE", "date", "date", "", true),
			col("born2", "DATE", "date", "date", "", true),
			col("zip2", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", true),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_born", Unique: true, Columns: []string{"born"}},
			{Name: "uq_pdate", Unique: true, Columns: []string{"pdate"}},
			{Name: "uq_code", Unique: true, Columns: []string{"code"}},
			{Name: "uq_zip", Unique: true, Columns: []string{"zip"}},
		},
		ForeignKeys: []CatalogFK{
			{Name: "fk_born", Columns: []string{"born2"}, RefDB: "shop", RefTable: "people", RefColumns: []string{"pdate"}},
		},
	}}}}
}

// genRunner builds the rule "use: <use>" + extra for a column of generalizeCatalog
// and returns a function that applies it to the text of one value.
func genRunner(t *testing.T, column, use, extra string) (func(string) (string, error), error) {
	t.Helper()
	reg := DefaultRegistry()
	src := "version: 1\nrules:\n  shop.people." + column + ":\n    use: " + use + "\n" + extra
	r, err := Parse([]byte(src), reg)
	if err != nil {
		return nil, err
	}
	plan, err := r.Resolve(generalizeCatalog(), reg, shapeSaltOf(t, shapeSalt))
	if err != nil {
		return nil, err
	}
	var cols []sqlvalue.Column
	idx := -1
	typeName := ""
	for i, c := range generalizeCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == column {
			idx, typeName = i, c.TypeName
		}
	}
	fn, err := plan.Table("shop", "people", cols)
	if err != nil {
		return nil, err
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
	}, nil
}

func mustRun(t *testing.T, column, use, extra string) func(string) (string, error) {
	t.Helper()
	fn, err := genRunner(t, column, use, extra)
	if err != nil {
		t.Fatalf("%s on %s: %v", use, column, err)
	}
	return fn
}

func TestGeneralizeDate(t *testing.T) {
	cases := []struct{ col, unit, in, want string }{
		{"born", "year", "2026-05-17", "2026-01-01"},
		{"born", "month", "2026-05-17", "2026-05-01"},
		{"born", "day", "2026-05-17", "2026-05-17"},
		{"born", "month", "2024-02-29", "2024-02-01"},
		{"seen", "year", "2026-05-17 12:34:56", "2026-01-01 00:00:00"},
		{"seen", "month", "2026-05-17 12:34:56", "2026-05-01 00:00:00"},
		{"seen", "day", "2026-05-17 12:34:56", "2026-05-17 00:00:00"},
		{"seen3", "day", "2026-05-17 12:34:56.789", "2026-05-17 00:00:00.000"},
		{"seen3", "month", "2026-05-17 23:59:59.001", "2026-05-01 00:00:00.000"},
		{"stamp", "day", "2026-05-17 12:34:56", "2026-05-17 00:00:00"},
		{"stamp", "year", "1999-12-31 23:59:59", "1999-01-01 00:00:00"},
	}
	for _, tc := range cases {
		fn := mustRun(t, tc.col, "generalize_date", "    unit: "+tc.unit+"\n")
		got, err := fn(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("%s %s %q = %q, %v; want %q", tc.col, tc.unit, tc.in, got, err, tc.want)
		}
	}
}

func TestGeneralizeDateErrors(t *testing.T) {
	for _, extra := range []string{"", "    unit: hour\n", "    unit: Year\n", "    unit: 3\n", "    unit: [year]\n"} {
		if _, err := genRunner(t, "born", "generalize_date", extra); err == nil {
			t.Errorf("unit %q was accepted", extra)
		}
	}
	for _, c := range []string{"i", "zip", "d"} {
		if _, err := genRunner(t, c, "generalize_date", "    unit: day\n"); err == nil {
			t.Errorf("column %s was accepted", c)
		}
	}
	fn := mustRun(t, "born", "generalize_date", "    unit: month\n")
	for _, bad := range []string{"", "0000-00-00", "2026-00-10", "2026-13-01", "2026-02-30", "2023-02-29", "2026-05-17 00:00:00", "2026/05/17", "abc", "2026-05-1x"} {
		_, err := fn(bad)
		if err == nil {
			t.Errorf("%q was accepted", bad)
			continue
		}
		if !strings.Contains(err.Error(), `"born"`) || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("error for %q: %v", bad, err)
		}
	}
	dt := mustRun(t, "seen", "generalize_date", "    unit: day\n")
	for _, bad := range []string{"2026-05-17", "2026-05-17 24:00:00", "2026-05-17 12:61:00", "2026-05-17T12:00:00", "2026-05-17 12:00:00.", "2026-05-17 12:00:00.1234567", "0000-00-00 00:00:00"} {
		if _, err := dt(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestBucket(t *testing.T) {
	cases := []struct{ col, size, in, want string }{
		{"i", "10", "37", "30"},
		{"i", "10", "30", "30"},
		{"i", "10", "0", "0"},
		{"i", "10", "9", "0"},
		{"i", "10", "-1", "-10"},
		{"i", "10", "-10", "-10"},
		{"i", "10", "-37", "-40"},
		{"i", "1", "37", "37"},
		{"ti", "10", "127", "120"},
		{"ti", "10", "-128", "-130"}, // out of range: see TestBucketOverflow
		{"tu", "100", "255", "200"},
		{"bi", "1000", "9223372036854775807", "9223372036854775000"},
		{"d", "10", "1234.56", "1230.00"},
		{"d", "0.5", "1234.56", "1234.50"},
		{"d", "0.25", "-0.10", "-0.25"},
		{"d", "2.5", "7.49", "5.00"},
		{"d", "0.01", "1.23", "1.23"},
		{"d", "10", "-0.01", "-10.00"},
		{"dw", "1000000000000000000", "12345678901234567890.1234567891", "12000000000000000000.0000000000"},
		{"dw", "0.0000000001", "1.1234567891", "1.1234567891"},
	}
	for _, tc := range cases {
		fn := mustRun(t, tc.col, "bucket", "    size: "+tc.size+"\n")
		got, err := fn(tc.in)
		if tc.col == "ti" && tc.in == "-128" {
			if err == nil {
				t.Errorf("tinyint -128 size 10 gave %q, want an error", got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s size %s %q = %q, %v; want %q", tc.col, tc.size, tc.in, got, err, tc.want)
		}
	}
}

func TestBucketOverflow(t *testing.T) {
	fn := mustRun(t, "d", "bucket", "    size: 100000000\n") // DECIMAL(10,2) holds 8 digits before the point
	if got, err := fn("99999999.99"); err != nil || got != "0.00" {
		t.Errorf("99999999.99 gave %q, %v; want 0.00", got, err)
	}
	if _, err := fn("-99999999.99"); err == nil {
		t.Error("-99999999.99 with size 1e8 became -100000000.00, which has too many digits, but no error")
	} else if strings.Contains(err.Error(), "99999999") {
		t.Errorf("the error holds a value: %v", err)
	}
	tu := mustRun(t, "tu", "bucket", "    size: 1\n")
	if _, err := tu("-1"); err == nil {
		t.Error("-1 in an unsigned column was accepted")
	}
}

func TestBucketErrors(t *testing.T) {
	for _, extra := range []string{"", "    size: 0\n", "    size: -5\n", "    size: 0.0\n", "    size: abc\n", "    size: true\n", "    size: 1e3\n", "    size: [1]\n"} {
		if _, err := genRunner(t, "i", "bucket", extra); err == nil {
			t.Errorf("size %q was accepted on an INT", extra)
		}
	}
	if _, err := genRunner(t, "i", "bucket", "    size: 2.5\n"); err == nil {
		t.Error("a fractional size was accepted on an INT")
	}
	if _, err := genRunner(t, "d", "bucket", "    size: 0.005\n"); err == nil {
		t.Error("a size with more decimals than the column was accepted on DECIMAL(10,2)")
	}
	for _, c := range []string{"f", "zip", "born"} {
		if _, err := genRunner(t, c, "bucket", "    size: 10\n"); err == nil {
			t.Errorf("column %s was accepted", c)
		}
	}
	fn := mustRun(t, "i", "bucket", "    size: 10\n")
	for _, bad := range []string{"", "abc", "1.5", "1e3", "--1", "99999999999"} {
		_, err := fn(bad)
		if err == nil {
			t.Errorf("%q was accepted", bad)
			continue
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the error for %q holds the value: %v", bad, err)
		}
	}
}

func TestKeepPrefix(t *testing.T) {
	fn := mustRun(t, "zip", "keep_prefix", "    n: 3\n")
	got, err := fn("123-4567")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "123-") || len(got) != 8 || got == "123-4567" {
		t.Errorf("123-4567 gave %q", got)
	}
	for _, c := range got[4:] {
		if c < '0' || c > '9' {
			t.Errorf("the tail %q is not digits", got[4:])
		}
	}
	again, _ := fn("123-4567")
	if again != got {
		t.Errorf("two calls differ: %q and %q", got, again)
	}
	// The whole value decides the tail: one tail under two heads gives two tails.
	if other, _ := fn("999-4567"); other[4:] == got[4:] {
		t.Errorf("one tail under two heads gave one replacement: %q %q", got, other)
	}
	// Characters and bytes are kept, for ASCII and for multibyte text.
	for _, in := range []string{"abcdef", "ab12cd-ef", "東京都千代田区", "日本abcあいう", "ñandú-ñandú", "😀😀😀😀😀"} {
		out, err := fn(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if len(out) != len(in) || utf8.RuneCountInString(out) != utf8.RuneCountInString(in) {
			t.Errorf("%q gave %q: the length changed", in, out)
		}
		if !strings.HasPrefix(out, firstRunes(in, 3)) {
			t.Errorf("%q gave %q: the prefix changed", in, out)
		}
		if out == in {
			t.Errorf("%q was not changed", in)
		}
	}
}

func firstRunes(s string, n int) string {
	i := 0
	for ; n > 0 && i < len(s); n-- {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return s[:i]
}

// A value of n characters or fewer would be kept whole, so it is replaced whole.
func TestKeepPrefixShortValues(t *testing.T) {
	fn := mustRun(t, "zip", "keep_prefix", "    n: 3\n")
	for _, in := range []string{"ab", "abc", "123", "日本"} {
		out, err := fn(in)
		if err != nil || out == in || len(out) != len(in) {
			t.Errorf("%q gave %q, %v: want a replaced value of the same length", in, out, err)
		}
	}
	if out, err := fn(""); err != nil || out != "" {
		t.Errorf("empty gave %q, %v", out, err)
	}
	// Four characters: one is replaced.
	out, err := fn("abcd")
	if err != nil || !strings.HasPrefix(out, "abc") || len(out) != 4 {
		t.Errorf("abcd gave %q, %v", out, err)
	}
}

func TestKeepPrefixCharsets(t *testing.T) {
	// A column of an unknown character set: ASCII is replaced, a character other than
	// ASCII in the part to replace is an error, and one in the prefix is kept.
	l1 := mustRun(t, "l1", "keep_prefix", "    n: 2\n")
	if out, err := l1("abcdef"); err != nil || !strings.HasPrefix(out, "ab") || len(out) != 6 {
		t.Errorf("latin1 ascii: %q, %v", out, err)
	}
	if out, err := l1("é1abc"); err != nil || !strings.HasPrefix(out, "é1") {
		t.Errorf("latin1 prefix: %q, %v", out, err)
	}
	if _, err := l1("ab\u00e9"); err == nil {
		t.Error("a non-ASCII character to replace in a latin1 column was accepted")
	} else if strings.Contains(err.Error(), "ab") {
		t.Errorf("the error holds a value: %v", err)
	}
	// utf8mb3 holds the characters the replacement writes (all of them are in the BMP).
	u3 := mustRun(t, "u3", "keep_prefix", "    n: 2\n")
	if out, err := u3("日本語テキスト"); err != nil || !strings.HasPrefix(out, "日本") {
		t.Errorf("utf8mb3: %q, %v", out, err)
	}
	// Invalid UTF-8 is an error that does not carry the value.
	zip := mustRun(t, "zip", "keep_prefix", "    n: 2\n")
	if _, err := zip("ab\xffcd"); err == nil {
		t.Error("invalid UTF-8 was accepted")
	}
}

func TestKeepPrefixErrors(t *testing.T) {
	for _, extra := range []string{"", "    n: 0\n", "    n: -1\n", "    n: 1.5\n", "    n: abc\n", "    n: 20\n", "    n: 25\n"} {
		if _, err := genRunner(t, "zip", "keep_prefix", extra); err == nil {
			t.Errorf("n %q was accepted on varchar(20)", extra)
		}
	}
	if _, err := genRunner(t, "short", "keep_prefix", "    n: 3\n"); err == nil {
		t.Error("n = length of the column was accepted")
	}
	if _, err := genRunner(t, "short", "keep_prefix", "    n: 2\n"); err != nil {
		t.Errorf("n 2 on varchar(3): %v", err)
	}
	if _, err := genRunner(t, "txt", "keep_prefix", "    n: 65536\n"); err == nil {
		t.Error("n above 65535 was accepted on TEXT")
	}
	if _, err := genRunner(t, "txt", "keep_prefix", "    n: 100\n"); err != nil {
		t.Errorf("n 100 on TEXT: %v", err)
	}
	for _, c := range []string{"i", "born", "d"} {
		if _, err := genRunner(t, c, "keep_prefix", "    n: 2\n"); err == nil {
			t.Errorf("column %s was accepted", c)
		}
	}
}

// keep_prefix needs a salt; the two others do not.
func TestGeneralizeSalt(t *testing.T) {
	reg := DefaultRegistry()
	for use, want := range map[string]bool{"generalize_date": false, "bucket": false, "keep_prefix": true} {
		tr, ok := reg.Lookup(use)
		if !ok {
			t.Fatalf("%s is not registered", use)
		}
		if tr.NeedsSalt != want || !tr.BreaksKeys || !tr.UniqueChecked || tr.BuildLeaf != nil {
			t.Errorf("%s: NeedsSalt=%v BreaksKeys=%v UniqueChecked=%v BuildLeaf=%v", use, tr.NeedsSalt, tr.BreaksKeys, tr.UniqueChecked, tr.BuildLeaf != nil)
		}
	}
	src := "version: 1\nrules:\n  shop.people.zip:\n    use: keep_prefix\n    n: 2\n"
	r, err := Parse([]byte(src), reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(generalizeCatalog(), reg, nil); err == nil {
		t.Error("keep_prefix without a salt was accepted")
	}
	src = "version: 1\nrules:\n  shop.people.i:\n    use: bucket\n    size: 10\n"
	r, err = Parse([]byte(src), reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(generalizeCatalog(), reg, nil); err != nil {
		t.Errorf("bucket without a salt: %v", err)
	}
}

// NULL stays NULL, and a different salt gives a different keep_prefix.
func TestGeneralizeNullAndDeterminism(t *testing.T) {
	reg := DefaultRegistry()
	for _, tc := range []struct{ column, use, extra string }{
		{"born", "generalize_date", "    unit: year\n"},
		{"i", "bucket", "    size: 10\n"},
		{"zip", "keep_prefix", "    n: 2\n"},
	} {
		src := "version: 1\nrules:\n  shop.people." + tc.column + ":\n    use: " + tc.use + "\n" + tc.extra
		r, err := Parse([]byte(src), reg)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := r.Resolve(generalizeCatalog(), reg, shapeSaltOf(t, shapeSalt))
		if err != nil {
			t.Fatal(err)
		}
		cols := []sqlvalue.Column{}
		idx := 0
		for i, c := range generalizeCatalog().Databases["shop"][0].Columns {
			cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
			if c.Name == tc.column {
				idx = i
			}
		}
		fn, err := plan.Table("shop", "people", cols)
		if err != nil {
			t.Fatal(err)
		}
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
		}
		row[idx] = sqlvalue.NewValue(cols[idx].TypeName, nil, true)
		if err := fn(row); err != nil {
			t.Fatalf("%s: %v", tc.use, err)
		}
		if !row[idx].IsNull() {
			t.Errorf("%s turned NULL into a value", tc.use)
		}
	}
	a := mustRun(t, "zip", "keep_prefix", "    n: 2\n")
	b, err := func() (func(string) (string, error), error) {
		reg := DefaultRegistry()
		r, _ := Parse([]byte("version: 1\nrules:\n  shop.people.zip:\n    use: keep_prefix\n    n: 2\n"), reg)
		plan, err := r.Resolve(generalizeCatalog(), reg, shapeSaltOf(t, "another-salt-0123456789"))
		if err != nil {
			return nil, err
		}
		cols := []sqlvalue.Column{}
		for _, c := range generalizeCatalog().Databases["shop"][0].Columns {
			cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		}
		fn, err := plan.Table("shop", "people", cols)
		if err != nil {
			return nil, err
		}
		return func(s string) (string, error) {
			row := make([]sqlvalue.Value, len(cols))
			for i, c := range cols {
				row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
			}
			row[12] = sqlvalue.NewValue("VARCHAR", []byte(s), false)
			err := fn(row)
			return string(row[12].Bytes()), err
		}, nil
	}()
	if err != nil {
		t.Fatal(err)
	}
	x, _ := a("12345678901234567890")
	y, _ := b("12345678901234567890")
	if x == y {
		t.Errorf("two salts gave one output %q", x)
	}
}

// A unique index and a foreign key follow the rules of the other transforms that
// can collide: the unique index is checked in the dump, a child side needs the
// same rule and arguments on the parent column.
func TestGeneralizeKeys(t *testing.T) {
	reg := DefaultRegistry()
	resolve := func(rules string) error {
		r, err := Parse([]byte("version: 1\nrules:\n"+rules), reg)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		_, err = r.Resolve(generalizeCatalog(), reg, shapeSaltOf(t, shapeSalt))
		return err
	}
	if err := resolve("  shop.people.pdate:\n    use: generalize_date\n    unit: month\n"); err == nil {
		t.Error("the parent of a foreign key without a rule on the child was accepted")
	}
	both := "  shop.people.pdate:\n    use: generalize_date\n    unit: month\n  shop.people.born2:\n    use: generalize_date\n    unit: month\n"
	if err := resolve(both); err != nil {
		t.Errorf("the same rule on both sides: %v", err)
	}
	other := "  shop.people.pdate:\n    use: generalize_date\n    unit: month\n  shop.people.born2:\n    use: generalize_date\n    unit: year\n"
	if err := resolve(other); err == nil {
		t.Error("other arguments on the two sides were accepted")
	}
	if err := resolve("  shop.people.code:\n    use: bucket\n    size: 10\n"); err != nil {
		t.Errorf("bucket on a unique index: %v", err)
	}
	if err := resolve("  shop.people.zip:\n    use: keep_prefix\n    n: 2\n"); err != nil {
		t.Errorf("keep_prefix on a unique index: %v", err)
	}
	if err := resolve("  shop.people.code:\n    use: bucket\n    size: 10\n    domain: x\n"); err == nil {
		t.Error("domain on bucket was accepted")
	}
	if err := resolve("  shop.people.zip:\n    use: keep_prefix\n    n: 2\n    domain: x\n"); err != nil {
		t.Errorf("domain on keep_prefix: %v", err)
	}
}
