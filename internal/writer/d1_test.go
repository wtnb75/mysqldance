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

// The D1 writer must be a Writer and a SingleFile.
var (
	_ Writer     = (*D1)(nil)
	_ SingleFile = (*D1)(nil)
)

// D1SchemaHasSQLiteSchemaAfterItsPragma: the schema is the SQLite one after
// PRAGMA defer_foreign_keys=on;, without BEGIN, COMMIT or PRAGMA foreign_keys.
func TestD1SchemaHasSQLiteSchemaAfterItsPragma(t *testing.T) {
	sc := relationalSchema()
	var mine, lite bytes.Buffer
	if err := NewD1(datafile.Options{}).WriteSchema(&mine, sc); err != nil {
		t.Fatal(err)
	}
	if err := NewSQLite(datafile.Options{}).WriteSchema(&lite, sc); err != nil {
		t.Fatal(err)
	}
	got := mine.String()
	if !strings.HasPrefix(got, d1Pragma) {
		t.Fatalf("D1 schema does not start with %q: %q", d1Pragma, got[:min(len(got), 80)])
	}
	want := d1Pragma + strings.TrimPrefix(lite.String(), sqlitePragma)
	if got != want {
		t.Errorf("D1 schema differs from the SQLite schema:\ngot  %q\nwant %q", got, want)
	}
	for _, banned := range []string{"BEGIN;", "COMMIT;", "PRAGMA foreign_keys"} {
		if strings.Contains(got, banned) {
			t.Errorf("D1 schema contains %q", banned)
		}
	}
}

// TestD1SchemaRefusesCaseCollidingTables: SQLite cannot hold two tables whose
// names differ only in case; D1 has no per-table file names to catch it, so the
// schema refuses it.
func TestD1SchemaRefusesCaseCollidingTables(t *testing.T) {
	sc := Schema{DB: "d", Tables: []source.TableInfo{
		{Name: "Foo", Columns: []sqlvalue.Column{{Name: "id", TypeName: "INT"}}},
		{Name: "foo", Columns: []sqlvalue.Column{{Name: "id", TypeName: "INT"}}},
	}, Defs: map[string]source.TableDef{
		"Foo": {Columns: []source.ColumnDef{{Name: "id", Type: "int", DataType: "int"}}},
		"foo": {Columns: []source.ColumnDef{{Name: "id", Type: "int", DataType: "int"}}},
	}}
	var b bytes.Buffer
	err := NewD1(datafile.Options{}).WriteSchema(&b, sc)
	if err == nil || !strings.Contains(err.Error(), "not case-sensitive") {
		t.Fatalf("WriteSchema = %v, want a case collision error", err)
	}
}

// The marked-output line comes right after the PRAGMA of the one D1 file, once.
func TestD1Marker(t *testing.T) {
	w := NewD1(datafile.Options{})
	w.SetMarker(testMark)
	var b bytes.Buffer
	if err := w.WriteSchema(&b, relationalSchema()); err != nil {
		t.Fatal(err)
	}
	text := b.String()
	if n := strings.Count(text, testMark+"\n"); n != 1 {
		t.Fatalf("the mark is there %d times, want 1", n)
	}
	if !strings.HasPrefix(text, d1Pragma+testMark+"\n") {
		t.Errorf("the mark does not follow the PRAGMA: %q", text[:min(len(text), 120)])
	}
}

// d1Table returns a two-column table for D1 row writer tests: id is the key,
// s holds the long text.
func d1Table() source.TableInfo {
	return source.TableInfo{
		Name: "t",
		Columns: []sqlvalue.Column{
			{Name: "id", TypeName: "INT"},
			{Name: "s", TypeName: "VARCHAR"},
		},
		OrderBy: []string{"id"},
	}
}

// d1Row returns a row of d1Table with s of n bytes.
func d1Row(n int) []sqlvalue.Value {
	return []sqlvalue.Value{
		sqlvalue.NewValue("INT", []byte("1"), false),
		sqlvalue.NewValue("VARCHAR", bytes.Repeat([]byte("a"), n), false),
	}
}

type d1Out struct {
	bytes.Buffer
	closed bool
}

func (o *d1Out) Close() error { o.closed = true; return nil }

// writeD1Row writes row to a fresh D1 row writer with opt and returns the
// output and the error of Write (or Close when Write succeeded).
func writeD1Row(t *testing.T, opt datafile.Options, row []sqlvalue.Value) (string, error) {
	t.Helper()
	var out d1Out
	w := NewD1(opt)
	rw, err := w.NewRowWriter("d", d1Table(), func() (io.WriteCloser, error) { return &out, nil })
	if err != nil {
		t.Fatal(err)
	}
	err = rw.Write(row)
	if cerr := rw.Close(); err == nil {
		err = cerr
	}
	return out.String(), err
}

// d1Head is the part of an INSERT statement before the values.
const d1Head = "INSERT INTO `t` VALUES\n"

// d1StatementLen is the length of a one-row INSERT statement for a value of n
// bytes of s: the head, "(1,'...')" and ";\n".
func d1StatementLen(n int) int {
	return len(d1Head) + (n + 6) + 2
}

// TestD1InsertStatementBoundary checks the 99,999 / 100,000 byte boundary of
// one D1 statement, with --max-insert-bytes above the D1 limit (the smaller
// limit is used).
func TestD1InsertStatementBoundary(t *testing.T) {
	// 99,999 bytes fits under the 100,000-byte limit of D1.
	n := 99999 - d1StatementLen(0)
	if got := d1StatementLen(n); got != 99999 {
		t.Fatalf("statement length = %d, want 99999", got)
	}
	out, err := writeD1Row(t, datafile.Options{MaxInsertBytes: 1 << 20}, d1Row(n))
	if err != nil {
		t.Fatalf("a 99,999-byte statement failed: %v", err)
	}
	if want := len(d1Head) + (n + 6) + 2; len(out) != want {
		t.Errorf("output length = %d, want %d", len(out), want)
	}
	for _, banned := range []string{"BEGIN", "COMMIT", "PRAGMA foreign_keys"} {
		if strings.Contains(out, banned) {
			t.Errorf("D1 data output contains %q", banned)
		}
	}

	// 100,000 bytes is not under the limit: an error, with the table, the row
	// key and the limit, and never the value.
	n = 100000 - d1StatementLen(0)
	out, err = writeD1Row(t, datafile.Options{MaxInsertBytes: 1 << 20}, d1Row(n))
	if err == nil {
		t.Fatalf("a 100,000-byte statement was accepted")
	}
	for _, want := range []string{`table "d.t"`, "row key (id=1)", "100000"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "aaaa") {
		t.Errorf("error shows the value: %q", err)
	}
	if out != "" {
		t.Errorf("a refused row wrote %d bytes", len(out))
	}
}

// TestD1SmallerMaxInsertBytes: a smaller --max-insert-bytes is kept and used as
// the exclusive limit.
func TestD1SmallerMaxInsertBytes(t *testing.T) {
	// A statement of 60 bytes with limit 60 is refused, with limit 61 it fits.
	n := 60 - d1StatementLen(0)
	out, err := writeD1Row(t, datafile.Options{MaxInsertBytes: 60}, d1Row(n))
	if err == nil {
		t.Fatalf("a 60-byte statement was accepted under limit 60")
	}
	if !strings.Contains(err.Error(), "limit of --target d1") || !strings.Contains(err.Error(), "60-byte") {
		t.Errorf("error = %q, want the 60-byte limit", err)
	}
	if out != "" {
		t.Errorf("a refused row wrote %q", out)
	}
	if _, err := writeD1Row(t, datafile.Options{MaxInsertBytes: 61}, d1Row(n)); err != nil {
		t.Errorf("a 60-byte statement under limit 61 failed: %v", err)
	}
}

// TestD1RowsPerFileIsRefused: --rows-per-file cannot be used with D1.
func TestD1RowsPerFileIsRefused(t *testing.T) {
	w := NewD1(datafile.Options{RowsPerFile: 10})
	_, err := w.NewRowWriter("d", d1Table(), func() (io.WriteCloser, error) { return &d1Out{}, nil })
	if err == nil || !strings.Contains(err.Error(), "--rows-per-file") {
		t.Fatalf("NewRowWriter = %v, want an error naming --rows-per-file", err)
	}
}

// TestD1EmptyTableWritesNothing: a table without rows contributes no bytes to
// the D1 file, and a row ends its statement.
func TestD1EmptyTableWritesNothing(t *testing.T) {
	var out d1Out
	rw, err := NewD1(datafile.Options{}).NewRowWriter("d", d1Table(), func() (io.WriteCloser, error) { return &out, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	if !out.closed || out.Len() != 0 {
		t.Errorf("empty table: closed=%v, wrote %q", out.closed, out.String())
	}
}
