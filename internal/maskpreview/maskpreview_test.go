package maskpreview

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// fakeReader serves the tables of one database from memory. It records the
// Limit of each read, and ignores it, as a table without a key does.
type fakeReader struct {
	tables map[string][]source.TableInfo
	rows   map[string][][]string // "db.table" -> rows; "<nil>" is NULL
	cur    string
	limits map[string]int
	failOn string
}

func (f *fakeReader) Use(_ context.Context, db string) error { f.cur = db; return nil }

func (f *fakeReader) Tables(context.Context) ([]source.TableInfo, error) {
	return f.tables[f.cur], nil
}

func (f *fakeReader) EachRow(_ context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	if f.limits == nil {
		f.limits = map[string]int{}
	}
	f.limits[f.cur+"."+t.Name] = t.Limit
	if t.Name == f.failOn {
		return errors.New("connection lost")
	}
	for _, r := range f.rows[f.cur+"."+t.Name] {
		row := make([]sqlvalue.Value, len(r))
		for i, c := range r {
			row[i] = sqlvalue.NewValue(t.Columns[i].TypeName, []byte(c), c == "<nil>")
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func testSalt(t *testing.T) *mask.Salt {
	t.Helper()
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	return &salt
}

func testCatalog() mask.Catalog {
	col := func(name string) mask.CatalogColumn {
		return mask.CatalogColumn{Name: name, TypeName: "VARCHAR", ColumnType: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4", Nullable: true}
	}
	table := func(name string) mask.CatalogTable {
		return mask.CatalogTable{
			Name: name, Columns: []mask.CatalogColumn{col("id"), col("email"), col("note")}, OrderBy: []string{"id"},
			Indexes: []mask.CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
		}
	}
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{"d": {table("t"), table("plain"), table("kept")}}}
}

func testPlan(t *testing.T, rulesYAML string) *mask.Plan {
	t.Helper()
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte(rulesYAML), reg)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := rules.Resolve(testCatalog(), reg, testSalt(t))
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

const testRules = "version: 1\nrules:\n" +
	"  d.t.email:\n    use: fixed\n    value: hidden@example.com\n" +
	"  d.t.note:\n    use: nullify\n" +
	"  d.kept.note:\n    use: keep\n"

func newFake(n int) *fakeReader {
	cols := []sqlvalue.Column{{Name: "id", TypeName: "VARCHAR"}, {Name: "email", TypeName: "VARCHAR"}, {Name: "note", TypeName: "VARCHAR"}}
	var rows [][]string
	for i := range n {
		rows = append(rows, []string{"id" + string(rune('a'+i)), "user" + string(rune('a'+i)) + "@real.example", "secret note"})
	}
	table := func(name string) source.TableInfo {
		return source.TableInfo{Name: name, Columns: cols, OrderBy: []string{"id"}}
	}
	return &fakeReader{
		tables: map[string][]source.TableInfo{"d": {table("kept"), table("plain"), table("t")}},
		rows:   map[string][][]string{"d.t": rows, "d.plain": rows, "d.kept": rows},
	}
}

// The columns that have a rule are shown, before and after, for the first rows
// of the table; a column without a rule is not shown.
func TestPreviewShowsBeforeAndAfter(t *testing.T) {
	r := newFake(5)
	got, err := Preview(context.Background(), r, testPlan(t, testRules), []string{"d.t"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Rows) != 3 {
		t.Fatalf("got %+v", got)
	}
	first := got[0].Rows[0]
	if len(first) != 2 {
		t.Fatalf("a row shows %d cells, want the 2 columns that have a rule: %+v", len(first), first)
	}
	want := []Cell{
		{Column: "d.t.email", Before: "'usera@real.example'", After: "'hidden@example.com'"},
		{Column: "d.t.note", Before: "'secret note'", After: "NULL"},
	}
	for i, c := range want {
		if first[i] != c {
			t.Errorf("cell %d = %+v, want %+v", i, first[i], c)
		}
	}
	if r.limits["d.t"] != 3 {
		t.Errorf("Limit of the read = %d, want 3", r.limits["d.t"])
	}
}

// A table with fewer rows than asked gives the rows it has, and a table with
// none says so.
func TestPreviewStopsAtTheRowsThereAre(t *testing.T) {
	r := newFake(2)
	got, err := Preview(context.Background(), r, testPlan(t, testRules), []string{"d.t"}, 5)
	if err != nil || len(got[0].Rows) != 2 {
		t.Fatalf("rows = %+v, %v", got, err)
	}
	r = newFake(0)
	got, err = Preview(context.Background(), r, testPlan(t, testRules), []string{"d.t"}, 5)
	if err != nil || len(got[0].Rows) != 0 {
		t.Fatalf("rows = %+v, %v", got, err)
	}
	var buf bytes.Buffer
	if err := Write(&buf, got); err != nil || !strings.Contains(buf.String(), "d.t: no rows") {
		t.Errorf("output = %q, %v", buf.String(), err)
	}
}

// More rows than asked are never shown, even from a reader that ignores Limit.
func TestPreviewCutsAtRows(t *testing.T) {
	r := newFake(5)
	got, err := Preview(context.Background(), r, testPlan(t, testRules), []string{"d.t"}, 2)
	if err != nil || len(got[0].Rows) != 2 {
		t.Fatalf("rows = %+v, %v", got, err)
	}
}

// A table that does not exist, a table no rule changes, and a table with only a
// keep rule are errors that say so; so is a table named twice.
func TestPreviewRefusesWhatItCannotShow(t *testing.T) {
	for name, c := range map[string]struct {
		specs []string
		want  string
	}{
		"missing":   {[]string{"d.nope"}, "d.nope does not exist"},
		"nodb":      {[]string{"x.t"}, "x.t does not exist"},
		"no rule":   {[]string{"d.plain"}, "no masking rule changes a value of d.plain"},
		"keep only": {[]string{"d.kept"}, "no masking rule changes a value of d.kept"},
		"twice":     {[]string{"d.t", "d.t"}, "d.t is given twice"},
		"bad spec":  {[]string{"dt"}, "DB.TABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Preview(context.Background(), newFake(3), testPlan(t, testRules), c.specs, 5)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// No error holds a value of the table, not even one that fails in the reader or
// the transform.
func TestPreviewErrorsHoldNoValue(t *testing.T) {
	r := newFake(3)
	r.failOn = "t"
	_, err := Preview(context.Background(), r, testPlan(t, testRules), []string{"d.t"}, 5)
	if err == nil || !strings.Contains(err.Error(), "d.t") {
		t.Fatalf("err = %v", err)
	}
	for _, v := range []string{"real.example", "secret note"} {
		if strings.Contains(err.Error(), v) {
			t.Errorf("the error holds a value: %v", err)
		}
	}
	// A rule that cannot be applied to the value stops with the error of the dump,
	// which names the column and the rule, never the value.
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  d.t.email:\n    use: hash_uuid\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	cat := testCatalog()
	cat.Databases["d"][0].Columns[1] = mask.CatalogColumn{Name: "email", TypeName: "CHAR", ColumnType: "char(36)", DataType: "char", CharacterSet: "utf8mb4", Nullable: true}
	plan, err := rules.Resolve(cat, reg, testSalt(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Preview(context.Background(), newFake(3), plan, []string{"d.t"}, 5)
	if err == nil {
		t.Fatal("a value that is not a UUID was accepted")
	}
	if strings.Contains(err.Error(), "real.example") {
		t.Errorf("the error holds a value: %v", err)
	}
}

// The text goes to a terminal, so a control character of a value cannot be
// written as it is.
func TestWriteEscapesControlCharacters(t *testing.T) {
	var buf bytes.Buffer
	err := Write(&buf, []TablePreview{{Table: "d.t", Rows: [][]Cell{{{Column: "d.t.note", Before: "'a\x1b[2Jb\tc'", After: "'x'"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(buf.String(), "\x1b\r") {
		t.Errorf("output has a raw control character: %q", buf.String())
	}
	if !strings.Contains(buf.String(), `\x1b[2J`) {
		t.Errorf("output = %q", buf.String())
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	cells := strings.Split(lines[len(lines)-1], "\t")
	if len(cells) != 3 || cells[0] != "d.t.note" {
		t.Errorf("the last line is not column, before, after: %q", lines[len(lines)-1])
	}
}
