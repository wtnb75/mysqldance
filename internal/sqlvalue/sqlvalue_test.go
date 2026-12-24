package sqlvalue

import "testing"

func TestLiteral(t *testing.T) {
	tests := []struct {
		name     string
		typeName string
		raw      []byte
		isNull   bool
		want     string
	}{
		{"int", "INT", []byte("42"), false, "42"},
		{"unsigned bigint", "UNSIGNED BIGINT", []byte("18446744073709551615"), false, "18446744073709551615"},
		{"lowercase int", "int", []byte("7"), false, "7"},
		{"null", "VARCHAR", nil, true, "NULL"},
		{"escape", "VARCHAR", []byte("a'b\\c\n\r\"\x00\x1a"), false, "'a\\'b\\\\c\\n\\r\\\"\\0\\Z'"},
		{"blob", "BLOB", []byte{0xDE, 0xAD}, false, "0xDEAD"},
		{"longblob", "LONGBLOB", []byte{0x0a, 0xff}, false, "0x0AFF"},
		{"empty blob", "BLOB", []byte{}, false, "''"},
		{"varbinary", "VARBINARY", []byte{0x01}, false, "0x01"},
		{"geometry", "GEOMETRY", []byte{0xab}, false, "0xAB"},
		// VECTOR(3) [1.5,2.5,3.5], as the server sends it (B-242).
		{"vector", "VECTOR", []byte("\x00\x00\xc0\x3f\x00\x00\x20\x40\x00\x00\x60\x40"), false, "0x0000C03F0000204000006040"},
		{"null vector", "VECTOR", nil, true, "NULL"},
		{"bit", "BIT", []byte{0x05}, false, "b'101'"},
		{"bit multi byte", "BIT", []byte{0x01, 0x00}, false, "b'100000000'"},
		{"bit zero", "BIT", []byte{0x00, 0x00}, false, "b'0'"},
		{"bit empty", "BIT", []byte{}, false, "b'0'"},
		{"decimal", "DECIMAL", []byte("1.50"), false, "1.50"},
		{"year", "YEAR", []byte("2024"), false, "2024"},
		{"invalid utf8", "VARCHAR", []byte{0xFF, 0xFE}, false, "'\xff\xfe'"},
		{"empty string", "VARCHAR", []byte{}, false, "''"},
		{"datetime", "DATETIME", []byte("2024-01-02 03:04:05"), false, "'2024-01-02 03:04:05'"},
		// "-0" alone is the integer 0 negated; only a float literal keeps the sign (B-059).
		{"double negative zero", "DOUBLE", []byte("-0"), false, "-0e0"},
		{"float negative zero", "FLOAT", []byte("-0"), false, "-0e0"},
		{"unsigned float negative zero", "UNSIGNED FLOAT", []byte("-0"), false, "-0e0"},
		// Any spelling of negative zero, such as a DOUBLE(M,D) display format.
		{"double negative zero decimals", "DOUBLE", []byte("-0.0"), false, "-0e0"},
		{"double negative zero exponent", "DOUBLE", []byte("-0e0"), false, "-0e0"},
		{"double zero decimals", "DOUBLE", []byte("0.0"), false, "0.0"},
		{"double zero", "DOUBLE", []byte("0"), false, "0"},
		{"double negative", "DOUBLE", []byte("-0.5"), false, "-0.5"},
		{"decimal negative zero text", "DECIMAL", []byte("-0"), false, "-0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Literal(tt.typeName, tt.raw, tt.isNull)
			if got != tt.want {
				t.Errorf("Literal(%q, %q, %v) = %q, want %q", tt.typeName, tt.raw, tt.isNull, got, tt.want)
			}
		})
	}
}

func TestValueLiteral(t *testing.T) {
	tests := []struct {
		name string
		v    Value
		want string
	}{
		{"null", NewValue("VARCHAR", nil, true), "NULL"},
		{"empty string is not null", NewValue("VARCHAR", []byte{}, false), "''"},
		{"int", NewValue("INT", []byte("42"), false), "42"},
		{"blob", NewValue("BLOB", []byte{0xDE, 0xAD}, false), "0xDEAD"},
		{"bit", NewValue("BIT", []byte{0x05}, false), "b'101'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.v.Literal(); got != tt.want {
				t.Errorf("Literal() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLiterals(t *testing.T) {
	row := []Value{NewValue("INT", []byte("1"), false), NewValue("VARCHAR", nil, true), NewValue("VARCHAR", []byte("a"), false)}
	got := Literals(row)
	want := []string{"1", "NULL", "'a'"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("Literals() = %q, want %q", got, want)
	}
}

func TestNewValueCopiesRaw(t *testing.T) {
	buf := []byte("abc")
	v := NewValue("VARCHAR", buf, false)
	copy(buf, "xyz") // database/sql reuses its RawBytes buffer on the next Scan
	if got := v.Literal(); got != "'abc'" {
		t.Errorf("Literal() = %q after the source buffer changed, want %q", got, "'abc'")
	}
}

func TestValueAccessors(t *testing.T) {
	v := NewValue("UNSIGNED INT", []byte("7"), false)
	if v.Type() != "UNSIGNED INT" || string(v.Bytes()) != "7" || v.IsNull() {
		t.Errorf("got type %q bytes %q null %v", v.Type(), v.Bytes(), v.IsNull())
	}
	if n := NewValue("INT", nil, true); !n.IsNull() || n.Bytes() != nil {
		t.Errorf("null value: IsNull %v Bytes %v", n.IsNull(), n.Bytes())
	}
}

// TestValueOriginal checks the original bytes of a value the character set could
// not round-trip (B-233): they are an extra, the existing accessors and the
// literal do not change, and NewValue never has any.
func TestValueOriginal(t *testing.T) {
	plain := NewValue("VARCHAR", []byte("?"), false)
	if _, _, ok := plain.Original(); ok {
		t.Error("NewValue: Original() ok = true, want false")
	}

	orig := []byte{0x85, 0x40}
	v := NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", orig)
	got, cs, ok := v.Original()
	if !ok || cs != "cp932" || string(got) != "\x85\x40" {
		t.Errorf("Original() = %x, %q, %v; want 8540, cp932, true", got, cs, ok)
	}
	// Everything else is the value read as utf8mb4.
	if v.Type() != "VARCHAR" || string(v.Bytes()) != "?" || v.IsNull() || v.Literal() != "'?'" {
		t.Errorf("type %q bytes %q null %v literal %q changed", v.Type(), v.Bytes(), v.IsNull(), v.Literal())
	}
	// The value keeps its own copy, as NewValue does.
	orig[0] = 0
	if got, _, _ := v.Original(); got[0] != 0x85 {
		t.Errorf("Original() changed with the source buffer: %x", got)
	}
}

func TestQuoteIdent(t *testing.T) {
	tests := map[string]string{
		"t":     "`t`",
		"a`b":   "`a``b`",
		"``":    "``````",
		"":      "``",
		"c,d e": "`c,d e`",
		"日本語":   "`日本語`",
	}
	for in, want := range tests {
		if got := QuoteIdent(in); got != want {
			t.Errorf("QuoteIdent(%q) = %q, want %q", in, got, want)
		}
	}
}

// A value with an original is written to a MySQL dump as a hex literal with its
// character set; Literal, which the sort key uses, stays the "?" (B-234).
func TestOutputLiteralOfOriginal(t *testing.T) {
	v := NewValueWithOriginal("VARCHAR", []byte("a?"), "cp932", []byte("a\x85\x40"))
	if got, want := v.OutputLiteral(), "_cp932 X'61"+"8540'"; got != want {
		t.Errorf("OutputLiteral() = %q, want %q", got, want)
	}
	if got := v.Literal(); got != "'a?'" {
		t.Errorf("Literal() = %q, want the ? literal", got)
	}
	plain := NewValue("VARCHAR", []byte("?"), false)
	if got := plain.OutputLiteral(); got != "'?'" {
		t.Errorf("OutputLiteral() of a plain value = %q", got)
	}
	if got := Literals([]Value{v, plain, NewValue("INT", nil, true)}); got[0] != v.OutputLiteral() || got[1] != "'?'" || got[2] != "NULL" {
		t.Errorf("Literals = %q", got)
	}
}

// A value whose original bytes could not be read (B-278) is marked, and is not
// one with original bytes.
func TestLostOriginal(t *testing.T) {
	v := NewValueWithLostOriginal("VARCHAR", []byte("?"), "cp932")
	if cs, ok := v.LostOriginal(); !ok || cs != "cp932" {
		t.Errorf("LostOriginal() = %q, %v", cs, ok)
	}
	if _, _, ok := v.Original(); ok {
		t.Error("Original() reports bytes")
	}
	if v.Literal() != "'?'" || v.IsNull() {
		t.Errorf("literal = %s", v.Literal())
	}
	for _, other := range []Value{
		NewValue("VARCHAR", []byte("?"), false),
		NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40}),
	} {
		if _, ok := other.LostOriginal(); ok {
			t.Errorf("%+v is lost", other)
		}
	}
}
