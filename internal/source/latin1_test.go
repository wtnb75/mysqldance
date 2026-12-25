package source

import (
	"encoding/hex"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// latin1Cols is a table whose latin1 column "a" is read as UTF-8 (B-126) and whose
// latin1 column "l" is not.
func latin1Cols() []sqlvalue.Column {
	return []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: "utf8"},
		{Name: "l", TypeName: "VARCHAR", CharacterSet: "latin1"},
	}
}

// A column read as text is selected as its bytes; the others are read as before.
func TestSelectListReadsLatin1AsUTF8AsBinary(t *testing.T) {
	if got, want := selectList(latin1Cols()), "`id`, CAST(`a` AS BINARY), `l`"; got != want {
		t.Errorf("selectList = %q, want %q", got, want)
	}
	cols := []sqlvalue.Column{
		{Name: "c", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: "cp932"},
		{Name: "e", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: "eucjp"},
	}
	if got, want := selectList(cols), "CAST(`c` AS BINARY), CAST(`e` AS BINARY)"; got != want {
		t.Errorf("selectList = %q, want %q", got, want)
	}
}

func latin1Table(key []string) TableInfo {
	return TableInfo{Name: "t", Columns: latin1Cols(), OrderBy: key, OrderByTypes: []string{"int"}}
}

func eachLatin1(rows *fakeRows, ti TableInfo) ([]string, error) {
	s := &Snapshot{sortMemory: 1 << 20}
	var got []string
	err := s.eachRowOf(rows, ti, func(row []sqlvalue.Value) error {
		got = append(got, strings.Join(sqlvalue.Literals(row), ","))
		return nil
	})
	return got, err
}

func hexBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Valid UTF-8 is passed on as the string it is; a NULL stays NULL.
func TestEachRowReadsLatin1AsUTF8(t *testing.T) {
	rows := &fakeRows{rows: [][][]byte{
		{[]byte("1"), []byte("é"), []byte("x")},
		{[]byte("2"), nil, nil},
	}}
	got, err := eachLatin1(rows, latin1Table([]string{"id"}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1,'é','x'", "2,NULL,NULL"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("rows = %q, want %q", got, want)
	}
}

// cp932 and EUC-JP values are decoded to UTF-8 text before the mask, the writer
// and the sorter see them; a NULL stays NULL.
func TestEachRowDecodesCP932AndEUCJP(t *testing.T) {
	cols := []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "c", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: "cp932"},
		{Name: "e", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: "eucjp"},
	}
	ti := TableInfo{Name: "t", Columns: cols, OrderBy: []string{"id"}, OrderByTypes: []string{"int"}}
	rows := &fakeRows{rows: [][][]byte{
		{[]byte("1"), hexBytes(t, "93FA967B8CEA82CC8365834C83588367"), hexBytes(t, "C6FCCBDCB8ECA4CEA5C6A5ADA5B9A5C8")},
		{[]byte("2"), hexBytes(t, "8160"), hexBytes(t, "8EC38EBD8EC4")},
		{[]byte("3"), nil, nil},
	}}
	got, err := eachLatin1(rows, ti)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"1,'日本語のテキスト','日本語のテキスト'",
		"2,'～','ﾃｽﾄ'",
		"3,NULL,NULL",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("rows = %q, want %q", got, want)
	}
}

// A value that is not UTF-8 names the table, the column and the key of the row,
// never the value.
func TestEachRowRejectsInvalidUTF8InALatin1Column(t *testing.T) {
	rows := &fakeRows{rows: [][][]byte{
		{[]byte("1"), []byte("ok"), []byte("x")},
		{[]byte("7"), []byte("SECRET\xe9"), []byte("x")},
	}}
	_, err := eachLatin1(rows, latin1Table([]string{"id"}))
	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	msg := err.Error()
	for _, want := range []string{"`t`", "`a`", "`id`=7", "UTF-8"} {
		if !strings.Contains(msg, want) {
			t.Errorf("err = %q, want it to contain %q", msg, want)
		}
	}
	if strings.Contains(msg, "SECRET") || strings.Contains(msg, "\xe9") {
		t.Errorf("err shows the value: %q", msg)
	}
}

// The message names the flag the run was given: the alias when only it was
// used (B-260).
func TestEachRowNamesTheLatin1Flag(t *testing.T) {
	for _, tt := range []struct{ flag, want string }{
		{"", "--latin1-as"},
		{"--latin1-as", "--latin1-as"},
		{"--latin1-as-utf8", "--latin1-as-utf8"},
	} {
		ti := latin1Table([]string{"id"})
		ti.Latin1Flag = tt.flag
		rows := &fakeRows{rows: [][][]byte{{[]byte("7"), []byte("a\xe9"), []byte("x")}}}
		_, err := eachLatin1(rows, ti)
		if err == nil || !strings.Contains(err.Error(), "but "+tt.want+" reads the column as UTF-8") {
			t.Errorf("Latin1Flag %q: err = %v, want it to name %s", tt.flag, err, tt.want)
		}
	}
}

// A cp932 or EUC-JP value that cannot be decoded names the table, the column,
// the encoding and the key of the row, never the value (B-260).
func TestEachRowRejectsInvalidCP932AndEUCJP(t *testing.T) {
	for _, tt := range []struct {
		name, enc, hex, label string
	}{
		{"cp932 C1", "cp932", "80", "cp932"},
		{"cp932 user-defined", "cp932", "F040", "cp932"},
		{"eucjp undefined", "eucjp", "80", "EUC-JP"},
		{"eucjp incomplete", "eucjp", "A1", "EUC-JP"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cols := []sqlvalue.Column{
				{Name: "id", TypeName: "INT"},
				{Name: "x", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: tt.enc},
			}
			ti := TableInfo{Name: "t", Columns: cols, OrderBy: []string{"id"}, OrderByTypes: []string{"int"}}
			rows := &fakeRows{rows: [][][]byte{
				{[]byte("1"), []byte("ok")},
				{[]byte("7"), hexBytes(t, tt.hex)},
			}}
			_, err := eachLatin1(rows, ti)
			if err == nil {
				t.Fatal("err = nil, want an error")
			}
			msg := err.Error()
			for _, want := range []string{"`t`", "`x`", "`id`=7", tt.label} {
				if !strings.Contains(msg, want) {
					t.Errorf("err = %q, want it to contain %q", msg, want)
				}
			}
			if strings.Contains(strings.ToUpper(msg), tt.hex) || strings.Contains(msg, "ok") {
				t.Errorf("err shows the value: %q", msg)
			}
		})
	}
}

// Without a key the row is named by its position in the read.
func TestEachRowInvalidUTF8WithoutAKeyNamesTheRowNumber(t *testing.T) {
	rows := &fakeRows{rows: [][][]byte{
		{[]byte("1"), []byte("ok"), []byte("x")},
		{[]byte("1"), []byte("ok"), []byte("x")},
		{[]byte("1"), []byte("\xff"), []byte("x")},
	}}
	_, err := eachLatin1(rows, latin1Table(nil))
	if err == nil || !strings.Contains(err.Error(), "row 3") {
		t.Errorf("err = %v, want one naming row 3", err)
	}
}

// The check comes before the mask, so a key the rules may hide must not reach the
// message: with a mask the row is named by its position.
func TestEachRowInvalidUTF8WithAMaskDoesNotShowTheKey(t *testing.T) {
	ti := latin1Table([]string{"id"})
	ti.Mask = func([]sqlvalue.Value) error { return nil }
	rows := &fakeRows{rows: [][][]byte{{[]byte("4242"), []byte("\xff"), []byte("x")}}}
	_, err := eachLatin1(rows, ti)
	if err == nil || !strings.Contains(err.Error(), "row 1") || strings.Contains(err.Error(), "4242") {
		t.Errorf("err = %v, want the row named as row 1 and no key value", err)
	}
}

// A key column that is itself read as text may be the invalid value, so such a
// key is not printed: the row is named by its position.
func TestEachRowInvalidUTF8KeyIsNotShown(t *testing.T) {
	for _, enc := range []string{"utf8", "cp932", "eucjp"} {
		t.Run(enc, func(t *testing.T) {
			cols := []sqlvalue.Column{{Name: "k", TypeName: "VARCHAR", CharacterSet: "latin1", Latin1Encoding: enc}}
			ti := TableInfo{Name: "t", Columns: cols, OrderBy: []string{"k"}, OrderByTypes: []string{"varchar"}}
			rows := &fakeRows{rows: [][][]byte{{[]byte("a\xe9")}}}
			_, err := eachLatin1(rows, ti)
			if err == nil || !strings.Contains(err.Error(), "row 1") ||
				strings.Contains(err.Error(), "\xe9") || strings.Contains(err.Error(), "61e9") || strings.Contains(err.Error(), "`k`=") {
				t.Errorf("err = %v, want the row named as row 1 and no key value", err)
			}
		})
	}
}
