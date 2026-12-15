package maskvalue

import (
	"bytes"
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

func catalog() mask.Catalog {
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{"shop": {
		{Name: "users", Columns: []mask.CatalogColumn{
			{Name: "id", TypeName: "UNSIGNED INT", ColumnType: "int unsigned", DataType: "int"},
			{Name: "email", TypeName: "VARCHAR", ColumnType: "varchar(60)", DataType: "varchar", CharacterSet: "utf8mb4"},
			{Name: "note", TypeName: "VARCHAR", ColumnType: "varchar(60)", DataType: "varchar", CharacterSet: "ascii"},
			{Name: "age", TypeName: "TINYINT", ColumnType: "tinyint", DataType: "tinyint"},
			{Name: "gone", Nullable: true, TypeName: "VARCHAR", ColumnType: "varchar(60)", DataType: "varchar", CharacterSet: "utf8mb4"},
			{Name: "keepme", TypeName: "VARCHAR", ColumnType: "varchar(60)", DataType: "varchar", CharacterSet: "utf8mb4"},
			{Name: "plain", TypeName: "VARCHAR", ColumnType: "varchar(60)", DataType: "varchar", CharacterSet: "utf8mb4"},
		}},
		{Name: "v", View: true, Columns: []mask.CatalogColumn{{Name: "email", TypeName: "VARCHAR", CharacterSet: "utf8mb4"}}},
	}}}
}

const rulesText = "version: 1\nrules:\n" +
	"  shop.users.email:\n    use: hash_keep_shape\n" +
	"  shop.users.note:\n    use: fixed\n    value: \"a\\\\b\"\n" +
	"  shop.users.age:\n    use: fixed\n    value: 7\n" +
	"  shop.users.gone:\n    use: nullify\n" +
	"  shop.users.keepme:\n    use: keep\n" +
	"  shop.users.id:\n    use: fixed\n    value: 1\n"

func plan(t *testing.T, salt string) *mask.Plan {
	t.Helper()
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte(rulesText), reg)
	if err != nil {
		t.Fatal(err)
	}
	var sp *mask.Salt
	if salt != "" {
		s, err := mask.LoadSalt("", func(string) string { return salt })
		if err != nil {
			t.Fatal(err)
		}
		sp = &s
	}
	p, err := rules.Resolve(catalog(), reg, sp)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, p *mask.Plan, spec, in string) (string, error) {
	t.Helper()
	key, err := mask.SplitKey(spec)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = Mask(strings.NewReader(in), &out, p, catalog(), key)
	return out.String(), err
}

const salt = "0123456789abcdef-test-salt"

func TestMaskOneValuePerLine(t *testing.T) {
	p := plan(t, salt)
	got, err := run(t, p, "shop.users.email", "alice@real.example\nbob@real.example\r\n\nlast")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	if len(lines) != 5 || lines[4] != "" {
		t.Fatalf("lines = %q", lines)
	}
	if lines[0] == "alice@real.example" || len(lines[0]) != len("alice@real.example") || lines[2] != "" && len(lines[2]) != 0 {
		t.Errorf("first line = %q, third = %q", lines[0], lines[2])
	}
	// The same value gives the same answer, wherever it stands.
	again, err := run(t, p, "shop.users.email", "bob@real.example\n")
	if err != nil || again != lines[1]+"\n" {
		t.Errorf("again = %q (%v), want %q", again, err, lines[1])
	}
	// Another salt gives another value.
	other, err := run(t, plan(t, "fedcba9876543210-other-salt"), "shop.users.email", "bob@real.example\n")
	if err != nil || other == again {
		t.Errorf("other salt: %q (%v)", other, err)
	}
	// Nothing in, nothing out.
	if got, err := run(t, p, "shop.users.email", ""); err != nil || got != "" {
		t.Errorf("empty input: %q, %v", got, err)
	}
}

func TestMaskRendersOneLine(t *testing.T) {
	p := plan(t, salt)
	if got, err := run(t, p, "shop.users.note", "x\n"); err != nil || got != "a\\\\b\n" {
		t.Errorf("backslash: %q, %v", got, err)
	}
	if got, err := run(t, p, "shop.users.gone", "x\n"); err != nil || got != "NULL\n" {
		t.Errorf("nullify: %q, %v", got, err)
	}
	if got, err := run(t, p, "shop.users.age", "12\n"); err != nil || got != "7\n" {
		t.Errorf("fixed: %q, %v", got, err)
	}
}

// A value or a column that does not fit stops the run, and the error holds the
// line number and never the value.
func TestMaskErrorsHoldNoValue(t *testing.T) {
	p := plan(t, salt)
	secret := "S3CRET-VALUE"
	for name, tc := range map[string]struct{ spec, in, want string }{
		"not a number":      {"shop.users.age", "5\n" + secret + "\n", "line 2"},
		"out of range":      {"shop.users.age", "300\n", "line 1"},
		"negative unsigned": {"shop.users.id", "-" + secret + "\n", "line 1"},
		"not utf8":          {"shop.users.email", "a\n\xff" + secret + "\n", "line 2"},
		"not ascii":         {"shop.users.note", "é" + secret + "\n", "line 1"},
		"no rule":           {"shop.users.plain", secret + "\n", "no masking rule"},
		"keep rule":         {"shop.users.keepme", secret + "\n", "no masking rule"},
		"no such column":    {"shop.users.nope", secret + "\n", "no such column"},
		"no such table":     {"shop.nope.email", secret + "\n", "does not exist"},
		"no such database":  {"nope.users.email", secret + "\n", "does not exist"},
		"a view":            {"shop.v.email", secret + "\n", "view"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := run(t, p, tc.spec, tc.in)
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error holds the value: %v", err)
			}
		})
	}
}

func TestParseValueByType(t *testing.T) {
	for _, tc := range []struct {
		typ, in string
		ok      bool
	}{
		{"INT", "-5", true}, {"INT", "2147483648", false}, {"UNSIGNED INT", "4294967295", true},
		{"MEDIUMINT", "8388608", false}, {"UNSIGNED MEDIUMINT", "16777215", true}, {"UNSIGNED MEDIUMINT", "16777216", false},
		{"BIGINT", "9223372036854775807", true}, {"UNSIGNED BIGINT", "18446744073709551615", true},
		{"DECIMAL", "-12", true}, {"DECIMAL", "1e3", false}, {"DECIMAL", "", false},
		{"DOUBLE", "1e3", true}, {"DOUBLE", "NaN", false}, {"FLOAT", "0.1", true}, {"FLOAT", "1e50", false},
		{"YEAR", "2024", true}, {"YEAR", "x", false},
		{"JSON", `{"a":1}`, true}, {"JSON", `{`, false},
		{"DATE", "anything", true}, {"BLOB", "\xff\x00", true},
	} {
		_, err := parseValue(mask.CatalogColumn{TypeName: tc.typ}, []byte(tc.in))
		if (err == nil) != tc.ok {
			t.Errorf("%s %q: err = %v, want ok = %v", tc.typ, tc.in, err, tc.ok)
		}
	}
	// The text is the bytes the server delivers, in their canonical form.
	for _, tc := range []struct{ typ, colType, in, want string }{
		{"INT", "int", "+5", "5"}, {"INT", "int", "007", "7"}, {"INT", "int", "-0", "0"},
		{"UNSIGNED BIGINT", "bigint unsigned", "+0012", "12"}, {"YEAR", "year", "02024", "2024"},
		{"DECIMAL", "decimal(10,2)", "1.5", "1.50"}, {"DECIMAL", "decimal(10,2)", "-012.50", "-12.50"},
		{"DECIMAL", "decimal(10,2)", "-0.00", "0.00"}, {"DECIMAL", "decimal(10,2)", "7", "7.00"},
		{"DECIMAL", "decimal(5)", "00042", "42"}, {"DECIMAL", "decimal", "5", "5"},
	} {
		got, err := parseValue(mask.CatalogColumn{TypeName: tc.typ, ColumnType: tc.colType}, []byte(tc.in))
		if err != nil || string(got) != tc.want {
			t.Errorf("%s %q = %q, %v; want %q", tc.colType, tc.in, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ colType, in string }{
		{"decimal(10,2)", "1.234"}, {"decimal(5,2)", "1234.5"}, {"decimal(5,2)", "1000"}, {"decimal(5)", "123456"},
	} {
		if _, err := parseValue(mask.CatalogColumn{TypeName: "DECIMAL", ColumnType: tc.colType}, []byte(tc.in)); err == nil {
			t.Errorf("%s %q: no error", tc.colType, tc.in)
		}
	}
	if got := trimEOL([]byte("a\r")); string(got) != "a\r" {
		t.Errorf("a carriage return with no newline = %q", got)
	}
	if got := trimEOL([]byte("a\r\n")); string(got) != "a" {
		t.Errorf("CRLF = %q", got)
	}
	if got, err := parseValue(mask.CatalogColumn{TypeName: "FLOAT"}, []byte("0.1")); err != nil || string(got) != "0.1" {
		t.Errorf("FLOAT 0.1 = %q, %v", got, err)
	}
	if _, err := parseValue(mask.CatalogColumn{TypeName: "VARCHAR", CharacterSet: "utf8mb3"}, []byte("😀")); err == nil {
		t.Error("a 4-byte character in utf8mb3: no error")
	}
}
