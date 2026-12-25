package writer

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// unmappableTarget is a writer of a target that cannot spell a character set
// (B-235), with the table and the rows its tests share.
type unmappableTarget struct {
	name   string
	writer func(replace bool) Writer
	table  func() source.TableInfo
	// row builds the row with the given id and a value in the column "s".
	row func(id string, s sqlvalue.Value) []sqlvalue.Value
}

func unmappableTargets() []unmappableTarget {
	pgInfo, _ := boolSchema()
	return []unmappableTarget{
		{
			name:   "sqlite",
			writer: func(r bool) Writer { return NewSQLite(datafile.Options{}).WithReplaceUnmappable(r) },
			table: func() source.TableInfo {
				return source.TableInfo{Name: "t", OrderBy: []string{"id"}, Columns: []sqlvalue.Column{
					{Name: "id", TypeName: "INT"},
					{Name: "s", TypeName: "VARCHAR", CharacterSet: "cp932"},
				}}
			},
			row: func(id string, s sqlvalue.Value) []sqlvalue.Value {
				return []sqlvalue.Value{sqlvalue.NewValue("INT", []byte(id), false), s}
			},
		},
		{
			name:   "cockroachdb",
			writer: func(r bool) Writer { return NewCockroachDB(datafile.Options{}).WithReplaceUnmappable(r) },
			table:  func() source.TableInfo { return pgInfo },
			row: func(id string, s sqlvalue.Value) []sqlvalue.Value {
				cell := func(typ, v string) sqlvalue.Value { return sqlvalue.NewValue(typ, []byte(v), false) }
				return []sqlvalue.Value{cell("INT", id), cell("TINYINT", "1"), cell("BIT", "\x01"), s, cell("TIMESTAMP", "2024-01-02 03:04:05")}
			},
		},
		{
			name:   "postgres",
			writer: func(r bool) Writer { return NewPostgres(datafile.Options{}).WithReplaceUnmappable(r) },
			table:  func() source.TableInfo { return pgInfo },
			row: func(id string, s sqlvalue.Value) []sqlvalue.Value {
				cell := func(typ, v string) sqlvalue.Value { return sqlvalue.NewValue(typ, []byte(v), false) }
				return []sqlvalue.Value{cell("INT", id), cell("TINYINT", "1"), cell("BIT", "\x01"), s, cell("TIMESTAMP", "2024-01-02 03:04:05")}
			},
		},
	}
}

func lostValue() sqlvalue.Value {
	return sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40})
}

func plainValue(s string) sqlvalue.Value { return sqlvalue.NewValue("VARCHAR", []byte(s), false) }

// By default a value with an original is an error that names the table, the
// column and the row key, and never the bytes (B-235).
func TestUnmappableValueIsAnErrorByDefault(t *testing.T) {
	for _, tg := range unmappableTargets() {
		t.Run(tg.name, func(t *testing.T) {
			parts := dataParts(tg.writer(false), "d", tg.table(), [][]sqlvalue.Value{
				tg.row("1", plainValue("x")), tg.row("7", lostValue()),
			})
			err := parts[0](io.Discard)
			if err == nil {
				t.Fatal("no error")
			}
			msg := err.Error()
			for _, want := range []string{
				`table "d.t"`, `column "s"`, "row key (id=7)", "character set cp932",
				"--target " + tg.name, "--target mysql", "--replace-unmappable",
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q lacks %q", msg, want)
				}
			}
			if strings.Contains(msg, "max_allowed_packet") {
				t.Errorf("error of a value with its bytes names max_allowed_packet: %q", msg)
			}
			if strings.Contains(strings.ToUpper(msg), "8540") {
				t.Errorf("error carries the bytes: %q", msg)
			}
		})
	}
}

// A key value is shown whole when short and plain, quoted when it could be read
// as the end of the part, as hex when it is not text, and cut when long.
func TestKeyText(t *testing.T) {
	long := strings.Repeat("a", 70)
	for _, tt := range []struct{ in, want string }{
		{"7", "7"},
		{"a, b=c", `"a, b=c"`},
		{"", `""`},
		{"\x00\xff", "0x00FF"},
		{long, long[:64] + "..."},
		{strings.Repeat("\x01", 70), "0x" + strings.Repeat("01", 64) + "..."},
	} {
		if got := keyText([]byte(tt.in)); got != tt.want {
			t.Errorf("keyText(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// A key column whose own value is unmappable is not shown as the "?" the server
// returned (a real "?" looks the same), and a long Japanese key is cut at a
// character, not in the middle of one.
func TestUnmappableKeyValueIsNamedAsSuch(t *testing.T) {
	tg := unmappableTargets()[0]
	tbl := tg.table()
	tbl.OrderBy = []string{"s"}
	parts := dataParts(tg.writer(false), "d", tbl, [][]sqlvalue.Value{tg.row("1", lostValue())})
	err := parts[0](io.Discard)
	if err == nil || !strings.Contains(err.Error(), "row key (s=<unmappable>)") {
		t.Fatalf("error = %v, want one with row key (s=<unmappable>)", err)
	}
	if got, want := keyText([]byte(strings.Repeat("あ", 30))), strings.Repeat("あ", 21)+"..."; got != want {
		t.Errorf("keyText of a long Japanese key = %q, want %q", got, want)
	}
}

// A value with an original past the columns of the row is an error, not a
// value written as "?" without a word.
func TestUnmappableValuePastTheColumnsIsAnError(t *testing.T) {
	tg := unmappableTargets()[0]
	row := append(tg.row("1", plainValue("x")), lostValue())
	for _, replace := range []bool{false, true} {
		err := dataParts(tg.writer(replace), "d", tg.table(), [][]sqlvalue.Value{row})[0](io.Discard)
		if err == nil || !strings.Contains(err.Error(), "more values than columns") {
			t.Errorf("replace=%v: error = %v, want one about more values than columns", replace, err)
		}
	}
}

// A table without a usable key says the row number instead.
func TestUnmappableErrorWithoutKeyNamesTheRow(t *testing.T) {
	tbl := unmappableTargets()[0].table()
	tbl.OrderBy = nil
	tg := unmappableTargets()[0]
	parts := dataParts(tg.writer(false), "d", tbl, [][]sqlvalue.Value{
		tg.row("1", plainValue("x")), tg.row("2", lostValue()),
	})
	err := parts[0](io.Discard)
	if err == nil || !strings.Contains(err.Error(), "row 2") {
		t.Fatalf("error = %v, want one that names row 2", err)
	}
}

// With the flag the value is written as it was before (the "?" the server
// returned), and one warning per column counts them, without a value.
func TestReplaceUnmappableWritesQuestionMarkAndWarns(t *testing.T) {
	for _, tg := range unmappableTargets() {
		t.Run(tg.name, func(t *testing.T) {
			open := func() (io.WriteCloser, error) { return &fileBuffer{}, nil }
			rw, err := tg.writer(true).NewRowWriter("d", tg.table(), open)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range [][]sqlvalue.Value{
				tg.row("1", lostValue()), tg.row("2", plainValue("x")), tg.row("3", lostValue()),
			} {
				if err := rw.Write(row); err != nil {
					t.Fatal(err)
				}
			}
			if err := rw.Close(); err != nil {
				t.Fatal(err)
			}
			ws := rw.(Warner).Warnings()
			if len(ws) != 1 {
				t.Fatalf("warnings = %+v, want 1", ws)
			}
			if ws[0].Table != "t" || ws[0].Info {
				t.Errorf("warning = %+v, want a WARN of table t", ws[0])
			}
			for _, want := range []string{"column `s`", "2 values", "cp932", "--replace-unmappable"} {
				if !strings.Contains(ws[0].Message, want) {
					t.Errorf("message %q lacks %q", ws[0].Message, want)
				}
			}
			if strings.Contains(strings.ToUpper(ws[0].Message), "8540") {
				t.Errorf("message carries the bytes: %q", ws[0].Message)
			}
		})
	}
}

func TestReplaceUnmappableOutputIsTheOldOne(t *testing.T) {
	for _, tg := range unmappableTargets() {
		t.Run(tg.name, func(t *testing.T) {
			render := func(s sqlvalue.Value) string {
				var b bytes.Buffer
				if err := dataParts(tg.writer(true), "d", tg.table(), [][]sqlvalue.Value{tg.row("1", s)})[0](&b); err != nil {
					t.Fatal(err)
				}
				return b.String()
			}
			if got, want := render(lostValue()), render(plainValue("?")); got != want {
				t.Errorf("output with a lost value:\n%s\nwant (same as a real ?):\n%s", got, want)
			}
		})
	}
}

// Rows without an original (an assigned value, a real "?") are as before, with
// or without the flag, and give no warning.
func TestUnmappableLeavesOtherRowsAlone(t *testing.T) {
	for _, tg := range unmappableTargets() {
		for _, replace := range []bool{false, true} {
			rw, err := tg.writer(replace).NewRowWriter("d", tg.table(), func() (io.WriteCloser, error) { return &fileBuffer{}, nil })
			if err != nil {
				t.Fatal(err)
			}
			if err := rw.Write(tg.row("1", plainValue("?"))); err != nil {
				t.Fatalf("%s replace=%v: %v", tg.name, replace, err)
			}
			if err := rw.Close(); err != nil {
				t.Fatal(err)
			}
			if ws := rw.(Warner).Warnings(); len(ws) != 0 {
				t.Errorf("%s replace=%v: warnings = %+v, want none", tg.name, replace, ws)
			}
		}
	}
}

func unreadValue() sqlvalue.Value {
	return sqlvalue.NewValueWithLostOriginal("VARCHAR", []byte("?"), "cp932")
}

// A value whose bytes the server could not give (B-278) is handled as one with
// original bytes: an error by default, "?" and a counted warning with the flag.
func TestUnreadOriginalIsUnmappable(t *testing.T) {
	for _, tg := range unmappableTargets() {
		t.Run(tg.name, func(t *testing.T) {
			rows := [][]sqlvalue.Value{tg.row("7", unreadValue())}
			err := dataParts(tg.writer(false), "d", tg.table(), rows)[0](io.Discard)
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range []string{`table "d.t"`, `column "s"`, "row key (id=7)", "character set cp932", "--replace-unmappable", "max_allowed_packet"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}

			open := func() (io.WriteCloser, error) { return &fileBuffer{}, nil }
			rw, err := tg.writer(true).NewRowWriter("d", tg.table(), open)
			if err != nil {
				t.Fatal(err)
			}
			if err := rw.Write(rows[0]); err != nil {
				t.Fatal(err)
			}
			if err := rw.Close(); err != nil {
				t.Fatal(err)
			}
			ws := rw.(Warner).Warnings()
			if len(ws) != 1 || !strings.Contains(ws[0].Message, "1 value ") || !strings.Contains(ws[0].Message, "cp932") {
				t.Errorf("warnings = %+v", ws)
			}

			render := func(s sqlvalue.Value) string {
				var b bytes.Buffer
				if err := dataParts(tg.writer(true), "d", tg.table(), [][]sqlvalue.Value{tg.row("1", s)})[0](&b); err != nil {
					t.Fatal(err)
				}
				return b.String()
			}
			if got, want := render(unreadValue()), render(plainValue("?")); got != want {
				t.Errorf("output:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// The MySQL writer cannot write such a value as a hex literal, so it stops and
// names the table and the column, never a value (B-278).
func TestMySQLUnreadOriginalIsAnError(t *testing.T) {
	tbl := source.TableInfo{Name: "t", OrderBy: []string{"id"}, Columns: []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "s", TypeName: "VARCHAR", CharacterSet: "cp932"},
	}}
	row := []sqlvalue.Value{sqlvalue.NewValue("INT", []byte("4711"), false),
		sqlvalue.NewValueWithLostOriginal("VARCHAR", []byte("SECRET?"), "cp932")}
	err := dataParts(NewMySQL(datafile.Options{}), "d", tbl, [][]sqlvalue.Value{row})[0](io.Discard)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{`table "d.t"`, `column "s"`, "character set cp932", "max_allowed_packet"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	for _, not := range []string{"SECRET", "4711"} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("error holds a value: %q", err)
		}
	}
}
