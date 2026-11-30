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

func origRow(id string, a, b sqlvalue.Value) []sqlvalue.Value {
	return []sqlvalue.Value{sqlvalue.NewValue("INT", []byte(id), false), a, b}
}

func hexTable() source.TableInfo {
	return source.TableInfo{Name: "t", OrderBy: []string{"id"}, Columns: []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "cp932"},
		{Name: "b", TypeName: "VARCHAR", CharacterSet: "sjis"},
	}}
}

// A value that kept its original bytes is written as a hex literal with its
// character set; the other values of the row are as before (B-234).
func TestMySQLWritesOriginalAsCharsetHexLiteral(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	plain := sqlvalue.NewValue("VARCHAR", []byte("x"), false)
	lost := sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40})
	parts := dataParts(w, "d", hexTable(), [][]sqlvalue.Value{origRow("1", lost, plain)})
	var got bytes.Buffer
	if err := parts[0](&got); err != nil {
		t.Fatal(err)
	}
	if want := "(1,_cp932 X'8540','x')"; !strings.Contains(got.String(), want) {
		t.Errorf("output %q lacks %q", got.String(), want)
	}
}

// One INFO per table and column with the number of values that had an original,
// in column order, and no value in the message.
func TestMySQLWarnsOncePerColumnWithCount(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	open := func() (io.WriteCloser, error) { return &fileBuffer{}, nil }
	rw, err := w.NewRowWriter("d", hexTable(), open)
	if err != nil {
		t.Fatal(err)
	}
	plain := sqlvalue.NewValue("VARCHAR", []byte("x"), false)
	lostA := sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40})
	lostB := sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "sjis", []byte{0xFA, 0x40})
	for _, row := range [][]sqlvalue.Value{
		origRow("1", lostA, plain), origRow("2", lostA, lostB), origRow("3", plain, plain), origRow("4", lostA, plain),
	} {
		if err := rw.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	ws := rw.(Warner).Warnings()
	if len(ws) != 2 {
		t.Fatalf("warnings = %+v, want 2", ws)
	}
	for i, want := range []string{"column `a`", "column `b`"} {
		if ws[i].Table != "t" || !ws[i].Info || !strings.Contains(ws[i].Message, want) {
			t.Errorf("warning %d = %+v, want an info about %s", i, ws[i], want)
		}
	}
	if !strings.Contains(ws[0].Message, "3 values") || !strings.Contains(ws[1].Message, "1 value ") {
		t.Errorf("counts wrong: %q, %q", ws[0].Message, ws[1].Message)
	}
	for _, m := range []string{ws[0].Message, ws[1].Message} {
		if strings.Contains(m, "8540") || strings.Contains(strings.ToUpper(m), "FA40") {
			t.Errorf("message carries a value: %q", m)
		}
	}
}

func TestMySQLNoWarningWithoutOriginals(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	rw, err := w.NewRowWriter("d", hexTable(), func() (io.WriteCloser, error) { return &fileBuffer{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	plain := sqlvalue.NewValue("VARCHAR", []byte("?"), false)
	if err := rw.Write(origRow("1", plain, plain)); err != nil {
		t.Fatal(err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	if ws := rw.(Warner).Warnings(); len(ws) != 0 {
		t.Errorf("warnings = %+v, want none", ws)
	}
}
