package checkrun

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/datafile"
	"mysqldance/internal/finding"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// fakeReader is a database as conversion.database reads it.
type fakeReader struct {
	tables   []source.TableInfo
	defs     map[string]source.TableDef
	triggers []schemafile.Trigger
	rows     map[string][][]sqlvalue.Value

	tablesErr, routinesErr, rowsErr error
	scans                           int
}

func (f *fakeReader) Tables(context.Context) ([]source.TableInfo, []source.Warning, error) {
	return f.tables, nil, f.tablesErr
}

func (f *fakeReader) Defs(context.Context) (map[string]source.TableDef, error) { return f.defs, nil }

func (f *fakeReader) Views(context.Context) ([]schemafile.View, map[string][]string, error) {
	return nil, nil, nil
}

func (f *fakeReader) Triggers(context.Context) ([]schemafile.Trigger, error) { return f.triggers, nil }

func (f *fakeReader) Routines(context.Context) ([]schemafile.Routine, error) {
	return nil, f.routinesErr
}

func (f *fakeReader) Events(context.Context) ([]schemafile.Event, error) { return nil, nil }

func (f *fakeReader) ScanRows(_ context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	f.scans++
	for _, r := range f.rows[t.Name] {
		if err := fn(r); err != nil {
			return err
		}
	}
	return f.rowsErr
}

// add adds a table with the columns of defs.
func (f *fakeReader) add(name string, defs []source.ColumnDef, rows ...[]string) {
	ti := source.TableInfo{Name: name}
	for _, c := range defs {
		ti.Columns = append(ti.Columns, sqlvalue.Column{Name: c.Name, TypeName: strings.ToUpper(c.DataType)})
	}
	f.tables = append(f.tables, ti)
	if f.defs == nil {
		f.defs, f.rows = map[string]source.TableDef{}, map[string][][]sqlvalue.Value{}
	}
	f.defs[name] = source.TableDef{Columns: defs}
	for _, r := range rows {
		row := make([]sqlvalue.Value, len(r))
		for i, v := range r {
			row[i] = sqlvalue.NewValue(ti.Columns[i].TypeName, []byte(v), v == "NULL")
		}
		f.rows[name] = append(f.rows[name], row)
	}
}

func column(name, dataType, columnType string) source.ColumnDef {
	return source.ColumnDef{Name: name, DataType: dataType, Type: columnType, Nullable: true}
}

func convert(t *testing.T, w writer.Writer, f *fakeReader, noScan bool) []finding.Finding {
	t.Helper()
	c := &conversion{w: w, target: source.TargetPostgres, noScan: noScan}
	switch w.(type) {
	case *writer.SQLite:
		c.target = source.TargetSQLite
	case *writer.D1:
		c.target = source.TargetD1
	}
	if err := c.database(context.Background(), "d", f); err != nil {
		t.Fatal(err)
	}
	c.constraints()
	Sort(c.out)
	return c.out
}

func postgresWriter() writer.Writer { return writer.NewPostgres(datafile.Options{}) }

func TestValuesPostgresCannotHoldAreCountedPerColumn(t *testing.T) {
	f := &fakeReader{}
	f.add("t", []source.ColumnDef{column("s", "varchar", "varchar(10)"), column("b", "tinyint", "tinyint(1)"), column("x", "bit", "bit(3)")},
		[]string{"a\x00b", "2", "\x08"},
		[]string{"\x00", "1", "\x07"},
		[]string{"ok", "0", "NULL"})
	got := convert(t, postgresWriter(), f, false)

	want := map[string]string{"d.t.s": "2 value(s)", "d.t.b": "1 value(s)", "d.t.x": "1 value(s)"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, g := range got {
		if g.ID != "C11" || g.Severity != finding.Error || g.Scope != finding.Column || !strings.HasPrefix(g.Message, want[g.Object]) {
			t.Errorf("unexpected result %+v", g)
		}
		// A value of the database is never in a result.
		for _, v := range []string{`"2"`, "0x08", `a\x00b`} {
			if strings.Contains(g.Message, v) {
				t.Errorf("the message holds the value %s: %s", v, g.Message)
			}
		}
	}
}

func TestZeroDatesAreLeftToC09(t *testing.T) {
	zero := "0000-00-00 00:00:00"
	d := column("made", "datetime", "datetime")
	d.Default = &zero
	f := &fakeReader{}
	f.add("t", []source.ColumnDef{column("d", "date", "date"), d},
		[]string{"0000-00-00", zero},
		[]string{"2020-00-10", "2020-01-00 01:02:03"})
	if got := convert(t, postgresWriter(), f, false); len(got) != 0 {
		t.Errorf("zero dates and zero defaults belong to C09: %+v", got)
	}
}

// A date that is not a zero date and still not a date (ALLOW_INVALID_DATES) stops
// the dump, and C09 does not count it.
func TestInvalidDatesAreC11(t *testing.T) {
	f := &fakeReader{}
	f.add("t", []source.ColumnDef{column("d", "date", "date")}, []string{"2020-02-31"}, []string{"2020-00-01"})
	got := convert(t, postgresWriter(), f, false)
	if len(got) != 1 || got[0].Object != "d.t.d" || !strings.HasPrefix(got[0].Message, "1 value(s)") {
		t.Errorf("got %+v", got)
	}
}

func TestStructureWarningsOfTheDumpAreWarns(t *testing.T) {
	for _, w := range []writer.Writer{postgresWriter(), writer.NewSQLite(datafile.Options{}), writer.NewD1(datafile.Options{})} {
		f := &fakeReader{triggers: []schemafile.Trigger{{Name: "tr", Table: "t"}}}
		gen := column("g", "int", "int")
		gen.Generated = true
		f.add("t", []source.ColumnDef{column("id", "int", "int"), gen})
		f.tables[0].Columns = f.tables[0].Columns[:1]
		for _, noScan := range []bool{false, true} {
			var msgs []string
			for _, g := range convert(t, w, f, noScan) {
				if g.ID != "C11" || g.Severity != finding.Warn || g.Scope != finding.Table || g.Object != "d.t" {
					t.Errorf("unexpected result %+v", g)
				}
				msgs = append(msgs, g.Message)
			}
			all := strings.Join(msgs, "\n")
			for _, want := range []string{"generated column `g` is not output", "trigger `tr` on table `t` is not output"} {
				if !strings.Contains(all, want) {
					t.Errorf("%T: no warning %q in %q", w, want, all)
				}
			}
		}
	}
}

// D1 takes every value like SQLite, so C11 does not read the rows.
func TestD1TargetInCheckTakesEveryValue(t *testing.T) {
	f := &fakeReader{}
	f.add("t", []source.ColumnDef{column("b", "tinyint", "tinyint(1)")}, []string{"2"})
	if got := convert(t, writer.NewD1(datafile.Options{}), f, false); len(got) != 0 || f.scans != 0 {
		t.Errorf("d1: %+v, %d scans", got, f.scans)
	}
}

func TestNoScanAndSQLiteReadNoRow(t *testing.T) {
	f := &fakeReader{}
	f.add("t", []source.ColumnDef{column("b", "tinyint", "tinyint(1)")}, []string{"2"})
	if got := convert(t, postgresWriter(), f, true); len(got) != 0 || f.scans != 0 {
		t.Errorf("--no-scan: %+v, %d scans", got, f.scans)
	}
	if got := convert(t, writer.NewSQLite(datafile.Options{}), f, false); len(got) != 0 || f.scans != 0 {
		t.Errorf("sqlite: %+v, %d scans", got, f.scans)
	}
}

func TestASchemaTheDumpCannotWriteIsAnError(t *testing.T) {
	// Both indexes would be named a__b__c in PostgreSQL.
	f := &fakeReader{}
	for _, n := range [][2]string{{"a", "b__c"}, {"a__b", "c"}} {
		f.add(n[0], []source.ColumnDef{column("id", "int", "int")})
		d := f.defs[n[0]]
		d.Indexes = []source.IndexDef{{Name: n[1], Parts: []source.IndexPart{{Column: "id"}}}}
		f.defs[n[0]] = d
	}
	got := convert(t, postgresWriter(), f, false)
	if len(got) != 1 || got[0].Severity != finding.Error || got[0].Scope != finding.Database || got[0].Object != "d" ||
		!strings.Contains(got[0].Message, "a__b__c") {
		t.Errorf("got %+v", got)
	}
}

func TestAPartThatCannotBeReadIsUnknown(t *testing.T) {
	denied := &mysql.MySQLError{Number: 1142, Message: "denied"}
	f := &fakeReader{routinesErr: denied, rowsErr: denied}
	f.add("t", []source.ColumnDef{column("id", "int", "int")})
	got := convert(t, postgresWriter(), f, false)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, g := range got {
		if g.Severity != finding.Unknown || !strings.Contains(g.Message, "denied") {
			t.Errorf("unexpected result %+v", g)
		}
	}
	if got := convert(t, postgresWriter(), &fakeReader{tablesErr: denied}, false); len(got) != 1 || got[0].Severity != finding.Unknown {
		t.Errorf("tables: %+v", got)
	}
}

func TestABrokenConnectionStopsTheCheck(t *testing.T) {
	// 3024: the query was stopped by max_execution_time.
	for _, err := range []error{mysql.ErrInvalidConn, context.Canceled, &mysql.MySQLError{Number: 3024}} {
		c := &conversion{w: postgresWriter(), target: source.TargetPostgres}
		if got := c.database(context.Background(), "d", &fakeReader{tablesErr: err}); !errors.Is(got, err) {
			t.Errorf("%v: got %v", err, got)
		}
	}
}

// C11 under --target cockroachdb uses the CockroachDB writer: values it cannot
// hold are found as for --target postgres, and indexes are written as for
// CockroachDB.
func TestCockroachDBTargetInCheck(t *testing.T) {
	f := &fakeReader{}
	f.add("t", []source.ColumnDef{
		column("s", "varchar", "varchar(10)"),
		column("b", "tinyint", "tinyint(1)"),
		{Name: "body", DataType: "longtext", Type: "longtext"},
	}, []string{"a\x00b", "2", "x"})
	d := f.defs["t"]
	d.Indexes = []source.IndexDef{{Name: "k", Parts: []source.IndexPart{{Column: "body", Prefix: true, PrefixLen: 10}}}}
	f.defs["t"] = d
	c := &conversion{w: writer.NewCockroachDB(datafile.Options{}), target: source.TargetCockroachDB}
	if err := c.database(context.Background(), "d", f); err != nil {
		t.Fatal(err)
	}
	Sort(c.out)
	var got, warns []string
	for _, g := range c.out {
		if g.ID != "C11" {
			t.Errorf("unexpected finding %+v", g)
		}
		switch g.Severity {
		case finding.Error:
			got = append(got, g.Object)
		case finding.Warn:
			warns = append(warns, g.Message)
		}
	}
	if len(got) != 2 {
		t.Errorf("C11 errors = %q, want values of s and b", got)
	}
	if len(warns) == 0 || !strings.Contains(strings.Join(warns, "\n"), "btree on the whole") {
		t.Errorf("C11 warnings = %q, want the CockroachDB index warning", warns)
	}
}
