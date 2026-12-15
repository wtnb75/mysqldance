package source

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/extsort"
	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

func strPart(name string, pos int) mask.KeyPart {
	return mask.KeyPart{Column: name, Position: pos, Kind: mask.KeyString}
}

func intPart(name string, pos int, unsigned bool) mask.KeyPart {
	return mask.KeyPart{Column: name, Position: pos, Kind: mask.KeyInt, Unsigned: unsigned}
}

func keyRow(cells ...string) []sqlvalue.Value {
	row := make([]sqlvalue.Value, len(cells))
	for i, c := range cells {
		row[i] = sqlvalue.NewValue("VARCHAR", []byte(c), false)
	}
	return row
}

// The key of a row compares, byte by byte, the way the server orders the same
// rows by the key: strings as binary (a prefix first), integers as numbers, a
// tuple column by column.
func TestOrderKeyOrdersLikeTheServer(t *testing.T) {
	cases := []struct {
		name  string
		parts []mask.KeyPart
		rows  [][]string // strictly increasing in the server's order
	}{
		{"strings are binary", []mask.KeyPart{strPart("s", 0)},
			[][]string{{""}, {"a"}, {"a\x00"}, {"a\x00b"}, {"a\x01"}, {"ab"}, {"b"}, {"é"}, {"あ"}}},
		{"a string that is the start of another comes first, in a tuple too",
			[]mask.KeyPart{strPart("a", 0), strPart("b", 1)},
			[][]string{{"a", "bc"}, {"a", "c"}, {"ab", "c"}, {"b", ""}}},
		{"signed integers", []mask.KeyPart{intPart("n", 0, false)},
			[][]string{{"-9223372036854775808"}, {"-10"}, {"-9"}, {"-1"}, {"0"}, {"1"}, {"9"}, {"10"}, {"9223372036854775807"}}},
		{"unsigned integers", []mask.KeyPart{intPart("n", 0, true)},
			[][]string{{"0"}, {"1"}, {"9223372036854775807"}, {"9223372036854775808"}, {"18446744073709551615"}}},
		{"zero-filled integers are numbers", []mask.KeyPart{intPart("n", 0, true)},
			[][]string{{"00002"}, {"00010"}}},
		{"a string, then an integer", []mask.KeyPart{strPart("s", 0), intPart("n", 1, false)},
			[][]string{{"a", "-5"}, {"a", "3"}, {"a\x00", "-100"}, {"b", "-100"}}},
		{"an integer in the middle", []mask.KeyPart{intPart("n", 1, false), strPart("s", 0)},
			[][]string{{"z", "-2"}, {"a", "1"}, {"b", "1"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var prev []byte
			for i, cells := range c.rows {
				key, err := appendOrderKey(nil, c.parts, keyRow(cells...))
				if err != nil {
					t.Fatalf("row %d: %v", i, err)
				}
				if i > 0 && bytes.Compare(prev, key) >= 0 {
					t.Errorf("row %d %q does not sort after row %d %q", i, cells, i-1, c.rows[i-1])
				}
				prev = key
			}
		})
	}
}

// A NULL or a text that is not an integer in a key column is an error that names
// the column and never the value.
func TestOrderKeyRefusesWhatItCannotSort(t *testing.T) {
	_, err := appendOrderKey(nil, []mask.KeyPart{strPart("s", 0)}, []sqlvalue.Value{sqlvalue.NewValue("VARCHAR", nil, true)})
	if err == nil || !strings.Contains(err.Error(), "`s`") || !strings.Contains(err.Error(), "NULL") {
		t.Errorf("NULL: err = %v", err)
	}
	_, err = appendOrderKey(nil, []mask.KeyPart{intPart("n", 0, false)}, keyRow("SECRET-12"))
	if err == nil || !strings.Contains(err.Error(), "`n`") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("not an integer: err = %v", err)
	}
	_, err = appendOrderKey(nil, []mask.KeyPart{intPart("n", 0, false)}, keyRow("9223372036854775808"))
	if err == nil {
		t.Error("a value above the signed range was accepted for a signed column")
	}
	_, err = appendOrderKey(nil, []mask.KeyPart{intPart("n", 0, true)}, keyRow("-1"))
	if err == nil {
		t.Error("a negative value was accepted for an unsigned column")
	}
}

func reorderTable(mk func([]sqlvalue.Value) error) TableInfo {
	return TableInfo{
		Name:         "t",
		Columns:      []sqlvalue.Column{{Name: "id", TypeName: "VARCHAR"}, {Name: "n", TypeName: "INT"}, {Name: "note", TypeName: "VARCHAR"}},
		OrderBy:      []string{"id", "n"},
		OrderByTypes: []string{"varchar", "int"},
		Reorder:      []mask.KeyPart{strPart("id", 0), intPart("n", 1, false)},
		Mask:         mk,
	}
}

// reverseID stands for a transform of the key: the order of its output is not the
// order of its input.
func reverseID(row []sqlvalue.Value) error {
	b := bytes.Clone(row[0].Bytes())
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	row[0] = sqlvalue.NewValue("VARCHAR", b, false)
	return nil
}

// A table whose key was transformed is passed on in the order of the new key,
// whatever the order it was read in, and the rows the sort holds are masked: a
// raw key never reaches a scratch file. One byte of memory makes it spill.
func TestEachRowSortsByTheMaskedKey(t *testing.T) {
	for _, memory := range []int64{1, 1 << 20} {
		t.Run(fmt.Sprint(memory), func(t *testing.T) {
			var files []*memFile
			s := &Snapshot{sortMemory: memory, sortFile: func() (extsort.File, error) {
				f := &memFile{}
				files = append(files, f)
				return f, nil
			}}
			// The raw ids are in the order Ab, Ba, Ca; reversed they are bA, aB, aC,
			// which sort aB, aC, bA.
			rows := &fakeRows{rows: [][][]byte{
				{[]byte("RAW-Ab"), []byte("2"), []byte("NOTE")},
				{[]byte("RAW-Ba"), []byte("2"), []byte("NOTE")},
				{[]byte("RAW-Ca"), []byte("-7"), []byte("NOTE")},
				{[]byte("RAW-Ba"), []byte("-3"), []byte("NOTE")}, // the same masked id, so n decides
			}}
			var got []string
			err := s.eachRowOf(rows, reorderTable(reverseID), func(row []sqlvalue.Value) error {
				got = append(got, strings.Join(sqlvalue.Literals(row), ","))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"'aB-WAR',-3,'NOTE'", "'aB-WAR',2,'NOTE'", "'aC-WAR',-7,'NOTE'", "'bA-WAR',2,'NOTE'"}
			if strings.Join(got, ";") != strings.Join(want, ";") {
				t.Errorf("rows = %v\nwant   %v", got, want)
			}
			if memory == 1 && len(files) == 0 {
				t.Error("the sort did not spill, so the test checks nothing")
			}
			for _, f := range files {
				if bytes.Contains(f.data, []byte("RAW-")) {
					t.Errorf("a raw key was written to a scratch file: %q", f.data)
				}
			}
		})
	}
}

// A table whose key is not transformed is streamed as the server ordered it.
func TestEachRowKeepsTheServerOrderWithoutReorder(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20}
	ti := reorderTable(reverseID)
	ti.Reorder = nil
	rows := &fakeRows{rows: [][][]byte{{[]byte("ab"), []byte("2"), nil}, {[]byte("bb"), []byte("1"), nil}}}
	var got []string
	if err := s.eachRowOf(rows, ti, func(row []sqlvalue.Value) error {
		got = append(got, string(row[0].Bytes()))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := "ba;bb"; strings.Join(got, ";") != want {
		t.Errorf("rows = %v, want %s", got, want)
	}
}

// A collision of the new key stops the read before the first row is passed on,
// and the error is the one of the check (no value).
func TestEachRowReorderCollisionStopsBeforeTheFirstRow(t *testing.T) {
	s := &Snapshot{sortMemory: 1 << 20, sortFile: func() (extsort.File, error) { return &memFile{}, nil }}
	ti := reorderTable(func(row []sqlvalue.Value) error {
		row[0] = sqlvalue.NewValue("VARCHAR", []byte("SAME"), false)
		return nil
	})
	ti.Unique = []mask.UniqueCheck{{Index: "PRIMARY", Columns: []string{"id"}, Positions: []int{0}, Fold: []bool{false}}}
	rows := &fakeRows{rows: [][][]byte{{[]byte("a"), []byte("1"), nil}, {[]byte("b"), []byte("1"), nil}}}
	called := false
	err := s.eachRowOf(rows, ti, func([]sqlvalue.Value) error { called = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "PRIMARY") || strings.Contains(err.Error(), "SAME") {
		t.Fatalf("err = %v", err)
	}
	if called {
		t.Error("a row was passed on before the collision was found")
	}
}

// The server need not order the rows of a table that is sorted afterwards.
func TestRowsQueryHasNoOrderByWhenTheKeyIsTransformed(t *testing.T) {
	s := &Snapshot{name: "db"}
	ti := reorderTable(nil)
	q, err := s.rowsQuery(ti)
	if err != nil || strings.Contains(q, "ORDER BY") {
		t.Errorf("query = %q, %v", q, err)
	}
	ti.Reorder = nil
	q, err = s.rowsQuery(ti)
	if err != nil || !strings.Contains(q, "ORDER BY CAST(`id` AS BINARY), `n`") {
		t.Errorf("without Reorder: query = %q, %v", q, err)
	}
}

// A table with a Limit and a key is read with LIMIT after the ORDER BY, so a
// preview does not make the server send the whole table. A table without a key
// is sorted by the reader, so it gets no LIMIT.
func TestRowsQueryLimit(t *testing.T) {
	s := &Snapshot{name: "db"}
	ti := reorderTable(nil)
	ti.Reorder = nil
	ti.Limit = 3
	q, err := s.rowsQuery(ti)
	if err != nil || !strings.HasSuffix(q, "ORDER BY CAST(`id` AS BINARY), `n` LIMIT 3") {
		t.Errorf("query = %q, %v", q, err)
	}
	ti.OrderBy, ti.OrderByTypes = nil, nil
	if q, err = s.rowsQuery(ti); err != nil || strings.Contains(q, "LIMIT") {
		t.Errorf("without a key: query = %q, %v", q, err)
	}
}
