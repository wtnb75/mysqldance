package summary

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
)

func cmp(t *testing.T, before, after string, opt Options) Result {
	t.Helper()
	res, err := Compare(strings.NewReader(before), strings.NewReader(after), opt)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestCompareEmptyAndOneSided(t *testing.T) {
	rows := "INSERT INTO t VALUES\n(1),\n(2),\n(3);\n"
	cases := []struct {
		name          string
		before, after string
		opt           Options
		want          Result
	}{
		{"both empty rows", "", "", Options{}, Result{Exact: true}},
		{"both empty lines", "", "", Options{Mode: Lines}, Result{Exact: true}},
		{"only after rows", "", rows, Options{}, Result{Added: 3, Exact: true}},
		{"only before rows", rows, "", Options{}, Result{Removed: 3, Exact: true}},
		{"only after lines", "", "a\nb\n", Options{Mode: Lines}, Result{Added: 2, Exact: true}},
		{"only before lines", "a\nb\nc", "", Options{Mode: Lines}, Result{Removed: 3, Exact: true}},
		{"identical rows", rows, rows, Options{}, Result{Exact: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cmp(t, c.before, c.after, c.opt); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestCompareRowsIgnoreSeparatorAndNonRowLines(t *testing.T) {
	// The same rows with different trailing separators and different framing
	// lines are equal; only lines starting with "(" are rows.
	before := "SET x;\nINSERT INTO t VALUES\n(1),\n(2);\nINSERT INTO t VALUES\n(3);\n"
	after := "INSERT INTO t (a) VALUES\n(1);\nINSERT INTO t (a) VALUES\n(2),\n(3),\n;\nUNLOCK;\n"
	want := Result{Exact: true}
	if got := cmp(t, before, after, Options{}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCompareRowsInsertDeleteUpdate(t *testing.T) {
	base := "(1),\n(2),\n(3),\n(4);\n"
	cases := []struct {
		name  string
		after string
		want  Result
	}{
		{"insert", "(1),\n(2),\n(2.5),\n(3),\n(4);\n", Result{Added: 1, Exact: true}},
		{"delete", "(1),\n(3),\n(4);\n", Result{Removed: 1, Exact: true}},
		{"update", "(1),\n(2),\n(33),\n(4);\n", Result{Added: 1, Removed: 1, Exact: true}},
		{"delete first", "(2),\n(3),\n(4);\n", Result{Removed: 1, Exact: true}},
		{"append", base + "(5);\n", Result{Added: 1, Exact: true}},
		{"truncate", "(1),\n(2);\n", Result{Removed: 2, Exact: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cmp(t, base, c.after, Options{}); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestCompareLinesVerbatim(t *testing.T) {
	// Outside the data files nothing is normalised: ";" and "," matter, and
	// every line counts.
	got := cmp(t, "a;\nb\nc\n", "a,\nb\nc\nd\n", Options{Mode: Lines})
	want := Result{Added: 2, Removed: 1, Exact: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCompareFinalLineWithoutNewline(t *testing.T) {
	got := cmp(t, "a\nb", "a\nb\n", Options{Mode: Lines})
	if want := (Result{Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCompareEmptyLinesCount(t *testing.T) {
	got := cmp(t, "a\n\nb\n", "a\nb\n", Options{Mode: Lines})
	if want := (Result{Removed: 1, Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// A long row is read without a line-length limit, and a separator that falls
// at a read boundary is still removed.
func TestCompareLongLines(t *testing.T) {
	for _, size := range []int{4 << 20, 4<<20 + 1, 65535, 65536, 65537, 4096, 4097} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			body := "(" + strings.Repeat("x", size-2) + ")"
			before := "(0),\n" + body + ",\n(9);\n"
			after := "(0);\n" + body + ";\n(9),\n"
			if got := cmp(t, before, after, Options{}); got != (Result{Exact: true}) {
				t.Errorf("same rows: got %+v", got)
			}
			// One byte different in the middle of the long row.
			changed := "(0);\n(" + strings.Repeat("x", size/2) + "y" + strings.Repeat("x", size-size/2-3) + ");\n(9),\n"
			if got := cmp(t, before, changed, Options{}); got != (Result{Added: 1, Removed: 1, Exact: true}) {
				t.Errorf("one long row changed: got %+v", got)
			}
		})
	}
}

// A long line that is not a row is skipped in rows mode.
func TestCompareLongNonRowLineIsSkipped(t *testing.T) {
	long := strings.Repeat("-- ", 1<<20)
	got := cmp(t, long+"\n(1);\n", "(1);\n", Options{})
	if want := (Result{Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func rowsFile(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "(%d,'row %d'),\n", i, i)
	}
	return b.String()
}

func TestCompareScatteredChanges(t *testing.T) {
	// Window larger than any gap, so the answer is exact.
	var before, after strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&before, "(%d),\n", i)
		switch i {
		case 100: // deleted
		case 2500: // updated
			fmt.Fprintf(&after, "(%d,'u'),\n", i)
		default:
			fmt.Fprintf(&after, "(%d),\n", i)
		}
		if i == 4000 { // inserted
			after.WriteString("(4000.5),\n")
		}
	}
	got := cmp(t, before.String(), after.String(), Options{Window: 128, MaxWindow: 128})
	if want := (Result{Added: 2, Removed: 2, Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCompareWindowGrows(t *testing.T) {
	// 3000 rows are replaced by 3000 others, then the streams agree again. The
	// gap is wider than the first window but fits the largest.
	before := rowsFile(0, 100) + rowsFile(1000, 4000) + rowsFile(200, 300)
	after := rowsFile(0, 100) + rowsFile(5000, 8000) + rowsFile(200, 300)
	got := cmp(t, before, after, Options{Window: 256, MaxWindow: 8192})
	if want := (Result{Added: 3000, Removed: 3000, Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCompareBeyondWindowIsNotExact(t *testing.T) {
	before := rowsFile(0, 100) + rowsFile(1000, 4000) + rowsFile(200, 300)
	after := rowsFile(0, 100) + rowsFile(5000, 8000) + rowsFile(200, 300)
	got := cmp(t, before, after, Options{Window: 256, MaxWindow: 1024})
	if got.Exact {
		t.Fatalf("Exact must be false when the gap exceeds the largest window: %+v", got)
	}
	// Whatever is not matched is counted as removed and added, so the counts
	// never fall below the true ones and the totals stay consistent.
	if got.Added < 3000 || got.Removed < 3000 {
		t.Errorf("counts below the true ones: %+v", got)
	}
	if got.Added-got.Removed != 0 {
		t.Errorf("rows are conserved: %+v", got)
	}
}

func TestCompareLongOneSidedStaysExact(t *testing.T) {
	// A side that is empty needs no search, however long the other one is.
	got := cmp(t, "", rowsFile(0, 50000), Options{Window: 16, MaxWindow: 16})
	if want := (Result{Added: 50000, Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The memory held does not depend on the input size: the number of entries
// kept at once stays within the largest window, however long the streams are.
func TestCompareBoundedMemory(t *testing.T) {
	opt := Options{Window: 512, MaxWindow: 2048}
	small := rowsFile(0, 5000)
	big := rowsFile(0, 400000)
	var peaks [2]int
	for i, in := range []string{small, big} {
		// Every 1000th row is changed on the after side.
		var after strings.Builder
		n := strings.Count(in, "\n")
		for r := range n {
			if r%1000 == 500 {
				fmt.Fprintf(&after, "(%d,'changed'),\n", r)
			} else {
				fmt.Fprintf(&after, "(%d,'row %d'),\n", r, r)
			}
		}
		res, st, err := compare(strings.NewReader(in), strings.NewReader(after.String()), opt)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Exact || res.Added != int64(n/1000) || res.Removed != int64(n/1000) {
			t.Fatalf("unexpected result for %d rows: %+v", n, res)
		}
		peaks[i] = st.peak
	}
	if limit := 2 * (2048 + 4096); peaks[1] > limit {
		t.Errorf("peak entries %d exceeds %d for the big input", peaks[1], limit)
	}
	if peaks[1] > 2*peaks[0]+8192 {
		t.Errorf("peak grew with the input: %d rows -> %d, %d rows -> %d", 5000, peaks[0], 400000, peaks[1])
	}
}

type errReader struct {
	data string
	err  error
	done bool
}

func (r *errReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	return copy(p, r.data), nil
}

func TestCompareReadError(t *testing.T) {
	boom := fmt.Errorf("boom")
	_, err := Compare(&errReader{data: "(1),\n(2", err: boom}, strings.NewReader("(1);\n"), Options{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("before error not reported: %v", err)
	}
	_, err = Compare(strings.NewReader("(1);\n"), &errReader{data: "(1),\n", err: boom}, Options{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("after error not reported: %v", err)
	}
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// streamBytes writes rows with a real datafile.Stream and returns the single
// file it produced.
func streamBytes(t *testing.T, rows [][]string, opt datafile.Options) string {
	t.Helper()
	var buf bytes.Buffer
	open := func() (io.WriteCloser, error) { return nopCloser{&buf}, nil }
	s := datafile.NewStream(open, "SET x;\n", "COMMIT;\n", func(s string) string { return "`" + s + "`" },
		"t", []string{"id", "v"}, true, nil, opt)
	for _, r := range rows {
		if err := s.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// Design 15.2: one row deleted, one inserted and one updated in a 5000-row table
// is +2 -2 once the trailing separators are ignored. Where a statement ends
// depends on the bytes since the previous cut, so the separators of nearby rows
// move; compared verbatim they would count as changes.
func TestCompareRealStreamOutput(t *testing.T) {
	mk := func(skip, update, insert int) [][]string {
		var rows [][]string
		for i := range 5000 {
			if i == skip {
				continue
			}
			v := fmt.Sprintf("'value %d'", i)
			if i == update {
				v = "'updated'"
			}
			rows = append(rows, []string{fmt.Sprint(i * 10), v})
			if i == insert {
				rows = append(rows, []string{fmt.Sprint(i*10 + 5), "'inserted'"})
			}
		}
		return rows
	}
	// A small byte cap makes the statement cuts depend on the preceding rows.
	opt := datafile.Options{RowsPerInsert: 50, MaxInsertBytes: 400}
	before := streamBytes(t, mk(-1, -1, -1), opt)
	after := streamBytes(t, mk(1000, 3000, 4000), opt)

	got := cmp(t, before, after, Options{Mode: Rows})
	if want := (Result{Added: 2, Removed: 2, Exact: true}); got != want {
		t.Errorf("rows mode: got %+v, want %+v", got, want)
	}
	raw := cmp(t, before, after, Options{Mode: Lines})
	if raw.Added+raw.Removed <= 4 {
		t.Errorf("the experiment is meaningless if verbatim lines already give %+v", raw)
	}
}

// A wide search grows the index; it must not stay that large for the small
// searches after it, because clearing a map costs time in proportion to its size.
func TestCompareIndexShrinksAfterWideSearch(t *testing.T) {
	before := rowsFile(0, 100) + rowsFile(1000, 4000) + rowsFile(200, 300)
	after := rowsFile(0, 100) + rowsFile(5000, 8000) + rowsFile(200, 300)
	s := &state{
		a:   newQueue(strings.NewReader(before), Rows),
		b:   newQueue(strings.NewReader(after), Rows),
		opt: Options{Window: 256, MaxWindow: 8192},
		idx: map[entry]int{},
	}
	if _, err := s.run(); err != nil {
		t.Fatal(err)
	}
	if len(s.idx) > 4*firstRadius {
		t.Errorf("index kept %d entries after the wide search", len(s.idx))
	}
}

func TestCompareErrorReturnsEmptyResult(t *testing.T) {
	res, err := Compare(&errReader{data: "(1),\n(2),\n", err: fmt.Errorf("boom")}, strings.NewReader("(9);\n"), Options{})
	if err == nil || res != (Result{}) {
		t.Errorf("got %+v, %v", res, err)
	}
}

// Two matches of the same cost (a at i=0,j=1 and b at i=1,j=0): the choice must
// not depend on the window.
func TestCompareTieBreakIndependentOfWindow(t *testing.T) {
	for _, w := range []int{2, 64, 4096} {
		got := cmp(t, "(a);\n(b);\n", "(b);\n(a);\n", Options{Window: w, MaxWindow: w})
		if want := (Result{Added: 1, Removed: 1, Exact: true}); got != want {
			t.Errorf("window %d: got %+v, want %+v", w, got, want)
		}
	}
}

// Both streams end exactly at the window: nothing lies beyond it, so the answer
// is exact.
func TestCompareEndsExactlyAtWindow(t *testing.T) {
	got := cmp(t, rowsFile(0, 100), rowsFile(1000, 1100), Options{Window: 100, MaxWindow: 100})
	if want := (Result{Added: 100, Removed: 100, Exact: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
