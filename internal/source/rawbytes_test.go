package source

import (
	"encoding/hex"
	"strings"
	"testing"

	"mysqldance/internal/extsort"
	"mysqldance/internal/sqlvalue"
)

// rawCols is a table with a cp932 column between an INT and a latin1 column, and a
// second cp932 column. Only the cp932 columns get the extra select item (B-233).
func rawCols() []sqlvalue.Column {
	return []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "cp932"},
		{Name: "l", TypeName: "VARCHAR", CharacterSet: "latin1"},
		{Name: "b", TypeName: "TEXT", CharacterSet: "cp932"},
	}
}

// TestSelectListAddsTheRawCheck checks that a column whose character set has
// unassigned codes is followed by the item that reads its original bytes, and that
// the other columns are read as before.
func TestSelectListAddsTheRawCheck(t *testing.T) {
	cols := rawCols()
	got := selectList(cols)
	want := "`id`, `a`, " + lossCheckSelect(cols[1]) + ", " + rawCheckSelect(cols[1]) +
		", `l`, `b`, " + lossCheckSelect(cols[3]) + ", " + rawCheckSelect(cols[3])
	if got != want {
		t.Errorf("selectList =\n%s\nwant\n%s", got, want)
	}
	// A table without such a column is read exactly as before.
	plain := []sqlvalue.Column{{Name: "id", TypeName: "INT"}, {Name: "l", TypeName: "VARCHAR", CharacterSet: "latin1"},
		{Name: "u", TypeName: "VARCHAR", CharacterSet: "utf8mb4"}, {Name: "x", TypeName: "BLOB"}}
	if got, want := selectList(plain), "`id`, `l`, `u`, `x`"; got != want {
		t.Errorf("selectList(plain) = %q, want %q", got, want)
	}
}

func rawTable(mask func([]sqlvalue.Value) error) TableInfo {
	return TableInfo{Name: "t", Columns: rawCols(), OrderBy: []string{"id"}, Mask: mask}
}

// rawRow is a row as the query of selectList returns it: id, a, a's loss check and
// raw check, l, b, b's loss check and raw check. A nil cell is NULL. The loss check
// is 1 where there is a raw value.
func rawRow(id, a, aRaw, l, b, bRaw string) [][]byte {
	flag := func(raw string) string {
		if raw == "<NULL>" {
			return "0"
		}
		return "1"
	}
	cell := func(s string) []byte {
		if s == "<NULL>" {
			return nil
		}
		return []byte(s)
	}
	return [][]byte{cell(id), cell(a), cell(flag(aRaw)), cell(aRaw), cell(l), cell(b), cell(flag(bRaw)), cell(bRaw)}
}

func collectRows(t *testing.T, s *Snapshot, ti TableInfo, rows *fakeRows) []([]sqlvalue.Value) {
	t.Helper()
	var got [][]sqlvalue.Value
	err := s.eachRowOf(rows, ti, func(row []sqlvalue.Value) error {
		got = append(got, append([]sqlvalue.Value(nil), row...))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func checkOriginal(t *testing.T, v sqlvalue.Value, want string) {
	t.Helper()
	got, cs, ok := v.Original()
	if want == "" {
		if ok {
			t.Errorf("Original() = %x, %q; want none", got, cs)
		}
		return
	}
	if !ok || cs != "cp932" || !strings.EqualFold(hex.EncodeToString(got), want) {
		t.Errorf("Original() = %x, %q, %v; want %s, cp932", got, cs, ok, want)
	}
}

// TestEachRowReadsTheOriginal checks that only the value the raw check returns
// gets its original bytes, the row keeps its width, and the value stays what the
// server converted ("?"), so the output does not change.
func TestEachRowReadsTheOriginal(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20}
	rows := &fakeRows{rows: [][][]byte{
		rawRow("1", "a?b", "618540"+"62", "x", "ok", "<NULL>"),
		rawRow("2", "あ", "<NULL>", "y", "?", "8540"),
		rawRow("3", "<NULL>", "<NULL>", "<NULL>", "<NULL>", "<NULL>"),
	}}
	got := collectRows(t, s, rawTable(nil), rows)
	if len(got) != 3 || len(got[0]) != 4 {
		t.Fatalf("rows = %d, width = %d; want 3 rows of 4 columns", len(got), len(got[0]))
	}
	// Literal is the value as read; the dump writes the original (OutputLiteral).
	lits := make([]string, len(got[0]))
	for i, v := range got[0] {
		lits[i] = v.Literal()
	}
	if joined := strings.Join(lits, ","); joined != "1,'a?b','x','ok'" {
		t.Errorf("row 1 = %s", joined)
	}
	checkOriginal(t, got[0][1], "61854062")
	checkOriginal(t, got[0][2], "")
	checkOriginal(t, got[0][3], "")
	checkOriginal(t, got[1][1], "")
	checkOriginal(t, got[1][3], "8540")
	for i, v := range got[2] {
		checkOriginal(t, v, "")
		if i > 0 && !v.IsNull() {
			t.Errorf("row 3 column %d is not NULL", i)
		}
	}
}

// A raw check that is not hex is an error naming the table and the column, never
// the value.
func TestEachRowRejectsABadRawCheck(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20}
	rows := &fakeRows{rows: [][][]byte{rawRow("1", "?", "SECRET", "x", "ok", "<NULL>")}}
	err := s.eachRowOf(rows, rawTable(nil), func([]sqlvalue.Value) error { return nil })
	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	if !strings.Contains(err.Error(), "`t`") || !strings.Contains(err.Error(), "`a`") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("err = %v", err)
	}
}

// The mask reads the value as before ("?"). A transform that builds a new value
// drops the original; one that leaves the value alone (keep) leaves it too.
func TestEachRowMaskAndTheOriginal(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20}
	mk := func() *fakeRows {
		return &fakeRows{rows: [][][]byte{rawRow("1", "?", "8540", "x", "?", "8540")}}
	}
	var seen string
	got := collectRows(t, s, rawTable(func(row []sqlvalue.Value) error {
		seen = string(row[1].Bytes())
		row[1] = sqlvalue.NewValue("VARCHAR", []byte("masked"), false) // a: rebuilt
		return nil                                                     // b: kept
	}), mk())
	if seen != "?" {
		t.Errorf("the mask saw %q, want %q", seen, "?")
	}
	checkOriginal(t, got[0][1], "")
	checkOriginal(t, got[0][3], "8540")
}

// A table without a key goes through the sort's scratch files; the original
// bytes must come back from them (and so must the order).
func TestEachRowKeepsTheOriginalThroughTheSort(t *testing.T) {
	s := &Snapshot{
		sortMemory: 1, // every row is spilled
		sortFile:   func() (extsort.File, error) { return &memFile{}, nil },
	}
	ti := rawTable(nil)
	ti.OrderBy = nil
	rows := &fakeRows{rows: [][][]byte{
		rawRow("2", "?", "8540", "x", "ok", "<NULL>"),
		rawRow("1", "plain", "<NULL>", "x", "?", "FA40"),
	}}
	got := collectRows(t, s, ti, rows)
	if len(got) != 2 {
		t.Fatalf("rows = %d", len(got))
	}
	// The rows are sorted by their text: "1,'plain',..." comes before "2,'?',...".
	if string(got[0][0].Bytes()) != "1" {
		t.Fatalf("first row id = %s", got[0][0].Bytes())
	}
	checkOriginal(t, got[0][1], "")
	checkOriginal(t, got[0][3], "FA40")
	checkOriginal(t, got[1][1], "8540")
	checkOriginal(t, got[1][3], "")
}

// lostRow is a row of rawCols whose value in a does not make the trip while the
// server gave no HEX for it (over max_allowed_packet, B-278); b is NULL.
func lostRow(id string) [][]byte {
	return [][]byte{[]byte(id), []byte("?"), []byte("1"), nil, []byte("x"), nil, []byte("0"), nil}
}

func checkLost(t *testing.T, v sqlvalue.Value, want bool) {
	t.Helper()
	cs, ok := v.LostOriginal()
	if ok != want || (want && cs != "cp932") {
		t.Errorf("LostOriginal() = %q, %v; want %v", cs, ok, want)
	}
}

// A value the loss check reports without a HEX is not taken for one that made the
// trip (B-278). A NULL value is not lost.
func TestEachRowMarksALostOriginal(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20}
	rows := &fakeRows{rows: [][][]byte{lostRow("1"), rawRow("2", "?", "8540", "x", "ok", "<NULL>")}}
	got := collectRows(t, s, rawTable(nil), rows)
	checkLost(t, got[0][1], true)
	checkOriginal(t, got[0][1], "")
	checkLost(t, got[0][3], false)
	checkLost(t, got[1][1], false)
	if got[0][1].Literal() != "'?'" {
		t.Errorf("literal = %s", got[0][1].Literal())
	}
}

// A loss check that is not 0 or 1 is an error that does not show the value.
func TestEachRowRejectsABadLossCheck(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20}
	row := lostRow("1")
	row[2] = []byte("SECRET")
	err := s.eachRowOf(&fakeRows{rows: [][][]byte{row}}, rawTable(nil), func([]sqlvalue.Value) error { return nil })
	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	if !strings.Contains(err.Error(), "`t`") || !strings.Contains(err.Error(), "`a`") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("err = %v", err)
	}
}

// The lost mark goes through the sort of a table without a key.
func TestEachRowKeepsTheLostMarkThroughTheSort(t *testing.T) {
	s := &Snapshot{
		sortMemory: 1,
		sortFile:   func() (extsort.File, error) { return &memFile{}, nil },
	}
	ti := rawTable(nil)
	ti.OrderBy = nil
	got := collectRows(t, s, ti, &fakeRows{rows: [][][]byte{lostRow("2"), rawRow("1", "?", "<NULL>", "x", "ok", "<NULL>")}})
	if len(got) != 2 {
		t.Fatalf("rows = %d", len(got))
	}
	checkLost(t, got[0][1], false)
	checkLost(t, got[1][1], true)
}
