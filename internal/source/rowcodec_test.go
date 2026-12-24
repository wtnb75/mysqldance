package source

import (
	"slices"
	"testing"

	"mysqldance/internal/sqlvalue"
)

func TestRowCodecRoundTrip(t *testing.T) {
	cols := []sqlvalue.Column{{TypeName: "int"}, {TypeName: "varchar"}, {TypeName: "blob"}, {TypeName: "varchar"}}
	row := []sqlvalue.Value{
		sqlvalue.NewValue("int", []byte("42"), false),
		sqlvalue.NewValue("varchar", nil, true),                 // NULL
		sqlvalue.NewValue("blob", []byte("\x00\xff\n'"), false), // binary
		sqlvalue.NewValue("varchar", []byte{}, false),           // empty string, not NULL
	}
	got, err := decodeRow(cols, encodeRow(nil, cols, row))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(row) {
		t.Fatalf("got %d values", len(got))
	}
	for i := range row {
		if got[i].IsNull() != row[i].IsNull() || !slices.Equal(got[i].Bytes(), row[i].Bytes()) || got[i].Type() != row[i].Type() {
			t.Errorf("column %d: got %+v, want %+v", i, got[i], row[i])
		}
	}
}

// TestRowCodecKeepsOriginal checks that the original bytes of a value (B-233)
// survive the sort's scratch file, and that a column that cannot have them (a
// character set without unassigned codes, or none) costs no extra byte.
func TestRowCodecKeepsOriginal(t *testing.T) {
	cols := []sqlvalue.Column{
		{TypeName: "VARCHAR", CharacterSet: "cp932"},
		{TypeName: "VARCHAR", CharacterSet: "cp932"},
		{TypeName: "VARCHAR", CharacterSet: "cp932"},
		{TypeName: "VARCHAR", CharacterSet: "latin1"},
		{TypeName: "INT"},
	}
	row := []sqlvalue.Value{
		sqlvalue.NewValueWithOriginal("VARCHAR", []byte("a?b"), "cp932", []byte("a\x85\x40b")),
		sqlvalue.NewValue("VARCHAR", []byte("あ"), false),
		sqlvalue.NewValue("VARCHAR", nil, true),
		sqlvalue.NewValue("VARCHAR", []byte("é"), false),
		sqlvalue.NewValue("INT", []byte("7"), false),
	}
	got, err := decodeRow(cols, encodeRow(nil, cols, row))
	if err != nil {
		t.Fatal(err)
	}
	for i := range row {
		if got[i].IsNull() != row[i].IsNull() || !slices.Equal(got[i].Bytes(), row[i].Bytes()) {
			t.Errorf("column %d: got %+v, want %+v", i, got[i], row[i])
		}
		wo, wcs, wok := row[i].Original()
		go_, gcs, gok := got[i].Original()
		if gok != wok || gcs != wcs || !slices.Equal(go_, wo) {
			t.Errorf("column %d: Original() = %x, %q, %v; want %x, %q, %v", i, go_, gcs, gok, wo, wcs, wok)
		}
	}

	// Only the columns of a character set with unassigned codes carry the extra
	// marker: the cells below are 1 + 3 (cp932, no original), 1 (NULL), 1 + 2
	// (latin1) and 1 + 1 (INT) bytes, plus 1 marker for each cp932 cell that is
	// not NULL, and the original of the first one.
	plain := []sqlvalue.Value{row[1], row[2], row[3], row[4]}
	if got, want := len(encodeRow(nil, cols[1:], plain)), (1+3+1)+1+(1+2)+(1+1); got != want {
		t.Errorf("encoded length = %d, want %d", got, want)
	}

	enc := encodeRow(nil, cols, row)
	for n := range len(enc) {
		if _, err := decodeRow(cols, enc[:n]); err == nil {
			t.Errorf("truncated to %d bytes: no error", n)
		}
	}
}

// TestRowCodecOriginalUsesTheColumnsCharacterSet checks that the character set of
// a decoded original is the column's, so the encoding need not store it.
func TestRowCodecOriginalUsesTheColumnsCharacterSet(t *testing.T) {
	cols := []sqlvalue.Column{{TypeName: "VARCHAR", CharacterSet: "sjis"}}
	row := []sqlvalue.Value{sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "sjis", []byte{0x85, 0x40})}
	got, err := decodeRow(cols, encodeRow(nil, cols, row))
	if err != nil {
		t.Fatal(err)
	}
	if o, cs, ok := got[0].Original(); !ok || cs != "sjis" || string(o) != "\x85\x40" {
		t.Errorf("Original() = %x, %q, %v", o, cs, ok)
	}
}

func TestRowCodecRejectsTruncated(t *testing.T) {
	cols := []sqlvalue.Column{{TypeName: "varchar"}, {TypeName: "varchar"}}
	row := []sqlvalue.Value{
		sqlvalue.NewValue("varchar", []byte("hello"), false),
		sqlvalue.NewValue("varchar", []byte("world"), false),
	}
	enc := encodeRow(nil, cols, row)
	for n := range len(enc) {
		if _, err := decodeRow(cols, enc[:n]); err == nil {
			t.Errorf("truncated to %d bytes: no error", n)
		}
	}
	if _, err := decodeRow(cols, append(slices.Clone(enc), 0)); err == nil {
		t.Errorf("trailing byte: no error")
	}
}

// Two rows that read the same text but hold other original bytes (B-233) are not
// equal records, so the sort must not tie them: extsort needs equal keys to mean
// equal records. A row without original bytes keeps the plain key.
func TestSortKeySeparatesOriginalBytes(t *testing.T) {
	cell := func(orig ...byte) []sqlvalue.Value {
		return []sqlvalue.Value{sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", orig)}
	}
	a, b := appendSortKey(nil, cell(0x85, 0x40)), appendSortKey(nil, cell(0x85, 0x41))
	if string(a) == string(b) {
		t.Errorf("rows with different original bytes share the key %q", a)
	}
	plain := appendSortKey(nil, []sqlvalue.Value{sqlvalue.NewValue("VARCHAR", []byte("?"), false)})
	if string(plain) != "'?'" {
		t.Errorf("plain key = %q, want %q", plain, "'?'")
	}
	if string(plain) == string(a) {
		t.Errorf("a row with original bytes ties with one without")
	}
	// The same bytes in another column are another row.
	two := func(first bool) []byte {
		o := sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40})
		n := sqlvalue.NewValue("VARCHAR", []byte("?"), false)
		if first {
			return appendSortKey(nil, []sqlvalue.Value{o, n})
		}
		return appendSortKey(nil, []sqlvalue.Value{n, o})
	}
	if string(two(true)) == string(two(false)) {
		t.Error("original bytes in different columns share a key")
	}
}

// The original bytes of a cell may hold 0x00 (ucs2 writes "A" as 00 41), so the
// suffix must be self-delimiting: these two rows differ, and their keys must too.
func TestSortKeyOriginalBytesAreDelimited(t *testing.T) {
	v := func(orig ...byte) sqlvalue.Value {
		return sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "ucs2", orig)
	}
	none := sqlvalue.NewValue("VARCHAR", []byte("?"), false)
	a := appendSortKey(nil, []sqlvalue.Value{v(0x00, 0x41), v(0x00, 0x42)})
	b := appendSortKey(nil, []sqlvalue.Value{v(0x00, 0x41, 0x00, 0x01, 0x00, 0x42), none})
	if string(a) == string(b) {
		t.Errorf("different rows share the key %q", a)
	}
}

// A literal never holds a 0x00 (appendSortKey relies on it to start the suffix).
func TestSortKeyLiteralsHoldNoNUL(t *testing.T) {
	row := []sqlvalue.Value{
		sqlvalue.NewValue("VARCHAR", []byte("a\x00b"), false),
		sqlvalue.NewValue("BLOB", []byte("\x00\x01"), false),
		sqlvalue.NewValue("BIT", []byte{0, 1}, false),
		sqlvalue.NewValue("VARBINARY", []byte{}, false),
	}
	if k := appendSortKey(nil, row); slices.Contains(k, 0) {
		t.Errorf("the key of a row without original bytes holds a 0x00: %q", k)
	}
}

func TestSortKeyMatchesJoinedLiterals(t *testing.T) {
	row := []sqlvalue.Value{
		sqlvalue.NewValue("int", []byte("2"), false),
		sqlvalue.NewValue("varchar", []byte("b"), false),
		sqlvalue.NewValue("varchar", nil, true),
	}
	want := "2,'b',NULL"
	if got := string(appendSortKey(nil, row)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The lost mark (B-278) survives the scratch file and is part of the sort key: a
// lost value and a real "?" are not equal records.
func TestRowCodecAndSortKeyKeepTheLostMark(t *testing.T) {
	cols := []sqlvalue.Column{{TypeName: "VARCHAR", CharacterSet: "cp932"}}
	lost := []sqlvalue.Value{sqlvalue.NewValueWithLostOriginal("VARCHAR", []byte("?"), "cp932")}
	plain := []sqlvalue.Value{sqlvalue.NewValue("VARCHAR", []byte("?"), false)}
	enc := encodeRow(nil, cols, lost)
	got, err := decodeRow(cols, enc)
	if err != nil {
		t.Fatal(err)
	}
	if cs, ok := got[0].LostOriginal(); !ok || cs != "cp932" {
		t.Errorf("LostOriginal() = %q, %v", cs, ok)
	}
	if _, _, ok := got[0].Original(); ok {
		t.Error("a lost value has no original")
	}
	for n := range len(enc) {
		if _, err := decodeRow(cols, enc[:n]); err == nil {
			t.Errorf("truncated to %d bytes: no error", n)
		}
	}
	if string(appendSortKey(nil, lost)) == string(appendSortKey(nil, plain)) {
		t.Error("a lost value ties with a real ?")
	}
}
