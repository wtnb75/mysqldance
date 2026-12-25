package latin1

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func fromHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeCP932(t *testing.T) {
	for _, tt := range []struct{ hex, want string }{
		{"93FA967B8CEA82CC8365834C83588367", "日本語のテキスト"},
		{"874087418742878A8760", "①②③㈱㌔"},
		{"EEE0ED95", "髙﨑"},
		{"C3BDC4", "ﾃｽﾄ"},
		{"8160", "～"},
		{"49443A313233208E52936391BE9859", "ID:123 山田太郎"},
		{"", ""},
		{"68656C6C6F", "hello"},
	} {
		got, err := Decode(CP932, fromHex(t, tt.hex))
		if err != nil {
			t.Errorf("Decode(cp932, %s): %v", tt.hex, err)
			continue
		}
		if string(got) != tt.want {
			t.Errorf("Decode(cp932, %s) = %q, want %q", tt.hex, got, tt.want)
		}
	}
}

func TestDecodeEUCJP(t *testing.T) {
	for _, tt := range []struct{ hex, want string }{
		{"C6FCCBDCB8ECA4CEA5C6A5ADA5B9A5C8", "日本語のテキスト"},
		{"8EC38EBD8EC4", "ﾃｽﾄ"},
		{"49443A31323320BBB3C5C4C2C0CFBA", "ID:123 山田太郎"},
		{"", ""},
		{"68656C6C6F", "hello"},
	} {
		got, err := Decode(EUCJP, fromHex(t, tt.hex))
		if err != nil {
			t.Errorf("Decode(eucjp, %s): %v", tt.hex, err)
			continue
		}
		if string(got) != tt.want {
			t.Errorf("Decode(eucjp, %s) = %q, want %q", tt.hex, got, tt.want)
		}
	}
}

func TestDecodeUTF8(t *testing.T) {
	in := []byte("あいう")
	got, err := Decode(UTF8, in)
	if err != nil || !bytes.Equal(got, in) {
		t.Errorf("Decode(utf8, %q) = %q, %v; want the same bytes", in, got, err)
	}
	// Valid UTF-8 stays as it was for --latin1-as-utf8 (B-126), including U+FFFD
	// and a C1 control character: the bytes are valid UTF-8 and unchanged.
	for _, s := range []string{"\uFFFD", "\u0080"} {
		if got, err := Decode(UTF8, []byte(s)); err != nil || string(got) != s {
			t.Errorf("Decode(utf8, %q) = %q, %v; want it unchanged", s, got, err)
		}
	}
	// A value that is not UTF-8 is an error, and the message never holds it.
	bad := []byte("SECRET\xe9")
	if _, err := Decode(UTF8, bad); err == nil {
		t.Error("Decode(utf8, invalid) succeeded")
	} else if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "\xe9") {
		t.Errorf("error shows the value: %q", err)
	}
}

// An undecodable value is an error for cp932 and EUC-JP: a byte sequence the
// table does not define (x/text gives U+FFFD), a C1 control character (U+0080
// to U+009F, which 0x80 gives in cp932), and the user-defined characters of
// cp932. The error names the encoding and never holds the value.
func TestDecodeRejectsUndecodableValues(t *testing.T) {
	for _, tt := range []struct {
		enc  Encoding
		hex  string
		want string
	}{
		{CP932, "80", "cp932"},      // U+0080, a C1 control character
		{CP932, "F040", "cp932"},    // a cp932 user-defined character (外字)
		{CP932, "F9FC", "cp932"},    // the end of the user-defined area
		{CP932, "81", "cp932"},      // a lead byte with no trail byte
		{CP932, "817F", "cp932"},    // 0x7F is not a trail byte
		{CP932, "FF", "cp932"},      // no character
		{CP932, "93FA81", "cp932"},  // valid then incomplete
		{EUCJP, "80", "EUC-JP"},     // no character
		{EUCJP, "A1", "EUC-JP"},     // a lead byte with no trail byte
		{EUCJP, "8EA0", "EUC-JP"},   // 0xA0 is not a half-width katakana
		{EUCJP, "C6FCFE", "EUC-JP"}, // valid then an invalid lead byte
	} {
		_, err := Decode(tt.enc, fromHex(t, tt.hex))
		if err == nil {
			t.Errorf("Decode(%s, %s) succeeded", tt.enc, tt.hex)
			continue
		}
		if !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Decode(%s, %s) = %v, want it to name %s", tt.enc, tt.hex, err, tt.want)
		}
		if strings.Contains(err.Error(), tt.hex) {
			t.Errorf("Decode(%s, %s) error holds the bytes: %v", tt.enc, tt.hex, err)
		}
	}
}

func TestEncodingNames(t *testing.T) {
	for e, want := range map[Encoding]string{UTF8: "UTF-8", CP932: "cp932", EUCJP: "EUC-JP"} {
		if got := e.Name(); got != want {
			t.Errorf("%q.Name() = %q, want %q", e, got, want)
		}
	}
	if _, err := ParseEncoding("sjis"); err == nil {
		t.Error("ParseEncoding(sjis) succeeded")
	}
	if _, err := Decode(Encoding("sjis"), []byte("x")); err == nil {
		t.Error("Decode(sjis) succeeded")
	}
}
