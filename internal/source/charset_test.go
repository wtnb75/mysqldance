package source

import (
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// TestHasUnassignedCodes pins the list B-233 found by round-tripping the codes of
// every character set of MySQL 8.4 (design document, section 11). The names in
// the second list are the ones that came back clean.
func TestHasUnassignedCodes(t *testing.T) {
	for cs := range strings.FieldsSeq("armscii8 big5 cp1250 cp1251 cp1256 cp1257 cp932 dec8 eucjpms euckr " +
		"gb18030 gb2312 gbk geostd8 greek hebrew hp8 sjis swe7 tis620 ucs2 ujis") {
		if !hasUnassignedCodes(cs) {
			t.Errorf("hasUnassignedCodes(%q) = false, want true", cs)
		}
	}
	for cs := range strings.FieldsSeq("ascii binary cp850 cp852 cp866 keybcs2 koi8r koi8u latin1 latin2 latin5 " +
		"latin7 macce macroman utf16 utf16le utf32 utf8mb3 utf8mb4 utf8 ") {
		if hasUnassignedCodes(cs) {
			t.Errorf("hasUnassignedCodes(%q) = true, want false", cs)
		}
	}
	if hasUnassignedCodes("") {
		t.Error(`hasUnassignedCodes("") = true, want false`)
	}
}

func TestHasUnassignedCodesIgnoresCase(t *testing.T) {
	if !hasUnassignedCodes("CP932") {
		t.Error(`hasUnassignedCodes("CP932") = false, want true`)
	}
}

// TestLossCheckSelect checks the item that says whether a value is lost, apart
// from its HEX (B-278). A NULL value is not lost; a comparison that gives NULL is.
func TestLossCheckSelect(t *testing.T) {
	got := lossCheckSelect(sqlvalue.Column{Name: "a`b", TypeName: "VARCHAR", CharacterSet: "cp932"})
	want := "CASE WHEN `a``b` IS NULL OR CONVERT(CONVERT(`a``b` USING utf8mb4) USING cp932) COLLATE cp932_bin = `a``b` COLLATE cp932_bin" +
		" THEN 0 ELSE 1 END"
	if got != want {
		t.Errorf("lossCheckSelect = %q, want %q", got, want)
	}
}

// TestRawCheckSelect checks the select item that finds a value the character set
// cannot give back (design document, section 11): the original bytes in hex when
// utf8mb4 cannot round-trip the value, and NULL otherwise.
func TestRawCheckSelect(t *testing.T) {
	got := rawCheckSelect(sqlvalue.Column{Name: "a`b", TypeName: "VARCHAR", CharacterSet: "cp932"})
	want := "CASE WHEN CONVERT(CONVERT(`a``b` USING utf8mb4) USING cp932) COLLATE cp932_bin = `a``b` COLLATE cp932_bin" +
		" THEN NULL ELSE HEX(CAST(`a``b` AS BINARY)) END"
	if got != want {
		t.Errorf("rawCheckSelect = %q, want %q", got, want)
	}
}
