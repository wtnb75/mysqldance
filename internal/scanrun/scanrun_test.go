package scanrun

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"hash/crc32"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/scan"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// fakeReader serves tables and rows from memory and records what is asked of it.
type fakeReader struct {
	tables map[string][]source.TableInfo // by database
	rows   map[string][][]sql.RawBytes   // by "db.table"; a nil cell is NULL
	cur    string
	read   []string // "db.table(col,col)" for each read
	failOn string   // table whose read fails
	// samples holds the Sample of each read, as "db.table".
	samples map[string]source.Sample
}

func (f *fakeReader) Use(_ context.Context, db string) error { f.cur = db; return nil }

func (f *fakeReader) Tables(context.Context) ([]source.TableInfo, error) {
	return f.tables[f.cur], nil
}

func (f *fakeReader) EachCells(_ context.Context, table string, cols []string, sample source.Sample, fn func([]sql.RawBytes) error) error {
	if f.samples == nil {
		f.samples = map[string]source.Sample{}
	}
	f.samples[f.cur+"."+table] = sample
	f.read = append(f.read, f.cur+"."+table+"("+strings.Join(cols, ",")+")")
	if table == f.failOn {
		return errors.New("connection lost")
	}
	// The fake keeps the full rows; it hands over only the columns asked for.
	info := f.table(table)
	for _, row := range f.rows[f.cur+"."+table] {
		if sample.Percent > 0 && sample.Percent < 100 {
			// The server's choice, as the fake sees it: a hash of the By columns.
			var key []string
			for _, b := range sample.By {
				for j, col := range info.Columns {
					if col.Name == b {
						key = append(key, string(row[j]))
					}
				}
			}
			if crc32.ChecksumIEEE([]byte(strings.Join(key, ",")))%100 >= uint32(sample.Percent) {
				continue
			}
		}
		cells := make([]sql.RawBytes, len(cols))
		for i, c := range cols {
			for j, col := range info.Columns {
				if col.Name == c {
					cells[i] = row[j]
				}
			}
		}
		if err := fn(cells); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeReader) table(name string) source.TableInfo {
	for _, t := range f.tables[f.cur] {
		if t.Name == name {
			return t
		}
	}
	return source.TableInfo{}
}

func cols(pairs ...string) []sqlvalue.Column {
	var out []sqlvalue.Column
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, sqlvalue.Column{Name: pairs[i], TypeName: pairs[i+1]})
	}
	return out
}

func row(cells ...string) []sql.RawBytes {
	out := make([]sql.RawBytes, len(cells))
	for i, c := range cells {
		if c != "\x00" { // "\x00" stands for NULL
			out[i] = sql.RawBytes(c)
		}
	}
	return out
}

func piiConfig(t *testing.T) *scan.Config {
	t.Helper()
	c, err := scan.WithBuiltin("pii")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRunCountsRowsAndScannedAndOrdersTheFindings(t *testing.T) {
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {
			{Name: "users", Columns: cols("id", "INT", "mail", "VARCHAR", "memo", "TEXT")},
		}},
		rows: map[string][][]sql.RawBytes{"shop.users": {
			// Two addresses in one value still count as one row.
			row("1", "a@example.com", "x a@example.com b@example.com"),
			row("2", "\x00", "nothing here"),
			row("3", "c@example.com", "\x00"),
			row("4", "plain", "d@example.com"),
		}},
	}
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, g := range got {
		lines = append(lines, g.DB+"."+g.Table+"."+g.Column+" "+g.Rule)
	}
	wantLines := []string{"shop.users.mail pii-email", "shop.users.memo pii-email"}
	if !slices.Equal(lines, wantLines) {
		t.Fatalf("findings = %v, want %v", lines, wantLines)
	}
	if got[0].Rows != 2 || got[0].Scanned != 3 {
		t.Errorf("mail: rows %d scanned %d, want 2 and 3 (a NULL is not scanned)", got[0].Rows, got[0].Scanned)
	}
	if got[1].Rows != 2 || got[1].Scanned != 3 {
		t.Errorf("memo: rows %d scanned %d, want 2 and 3", got[1].Rows, got[1].Scanned)
	}
}

func TestRunSkipsColumnsThatAreNotText(t *testing.T) {
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {
			{Name: "blobs", Columns: cols("a", "BLOB", "b", "VARBINARY", "c", "BINARY", "d", "BIT", "e", "GEOMETRY", "f", "LONGBLOB", "g", "VECTOR")},
			{Name: "mixed", Columns: cols("img", "BLOB", "name", "VARCHAR", "flag", "BIT", "kind", "ENUM", "doc", "JSON", "n", "DECIMAL", "d", "DATETIME")},
		}},
		rows: map[string][][]sql.RawBytes{},
	}
	if _, err := Run(context.Background(), f, piiConfig(t), []string{"shop"}); err != nil {
		t.Fatal(err)
	}
	// The table of binary columns is not read at all, and the others are read
	// without their binary columns.
	want := []string{"shop.mixed(name,kind,doc,n,d)"}
	if !slices.Equal(f.read, want) {
		t.Errorf("reads = %v, want %v", f.read, want)
	}
}

func TestRunUsesEachDatabaseAndTheFullPath(t *testing.T) {
	// A path rule sees DB.TABLE.COLUMN.
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"by-path\"\npath = '^blog\\.posts\\.author$'\n"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeReader{
		tables: map[string][]source.TableInfo{
			"shop": {{Name: "posts", Columns: cols("author", "VARCHAR")}},
			"blog": {{Name: "posts", Columns: cols("author", "VARCHAR")}},
		},
		rows: map[string][][]sql.RawBytes{
			"shop.posts": {row("x")},
			"blog.posts": {row("y"), row("z")},
		},
	}
	got, err := Run(context.Background(), f, cfg, []string{"shop", "blog"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].DB != "blog" || got[0].Rows != 2 || got[0].Scanned != 2 {
		t.Errorf("findings = %+v", got)
	}
	if !slices.Equal(f.read, []string{"shop.posts(author)", "blog.posts(author)"}) {
		t.Errorf("reads = %v", f.read)
	}
}

func TestRunFindingsAreSortedByBytes(t *testing.T) {
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"b\"\nregex = 'v'\n[[rules]]\nid = \"a\"\nregex = 'v'\n"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"db2": {{Name: "t", Columns: cols("c", "VARCHAR")}}, "db1": {
			{Name: "t2", Columns: cols("c", "VARCHAR")}, {Name: "T1", Columns: cols("z", "VARCHAR", "a", "VARCHAR")},
		}},
		rows: map[string][][]sql.RawBytes{
			"db2.t": {row("v")}, "db1.t2": {row("v")}, "db1.T1": {row("v", "v")},
		},
	}
	got, err := Run(context.Background(), f, cfg, []string{"db2", "db1"})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, g := range got {
		lines = append(lines, g.DB+"."+g.Table+"."+g.Column+"."+g.Rule)
	}
	want := []string{
		"db1.T1.a.a", "db1.T1.a.b", "db1.T1.z.a", "db1.T1.z.b",
		"db1.t2.c.a", "db1.t2.c.b", "db2.t.c.a", "db2.t.c.b",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("order = %v\nwant    %v", lines, want)
	}
}

func TestRunFailureNamesTheTableAndNoValue(t *testing.T) {
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {{Name: "users", Columns: cols("mail", "VARCHAR")}}},
		failOn: "users",
	}
	_, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err == nil || !strings.Contains(err.Error(), "shop.users") || !strings.Contains(err.Error(), "connection lost") {
		t.Errorf("err = %v", err)
	}
}

func jsonTable(rows ...string) *fakeReader {
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {{Name: "docs", Columns: cols("id", "INT", "doc", "JSON")}}},
		rows:   map[string][][]sql.RawBytes{},
	}
	for i, r := range rows {
		f.rows["shop.docs"] = append(f.rows["shop.docs"], row(strconv.Itoa(i), r))
	}
	return f
}

func emailPaths(t *testing.T, got []Finding) []string {
	t.Helper()
	var out []string
	for _, g := range got {
		if g.Rule == "pii-email" {
			out = append(out, g.Path)
		}
	}
	return out
}

func TestRunReportsTheLeavesOfAJSONColumnByPath(t *testing.T) {
	f := jsonTable(`{"profile":{"email":"a@example.com"},"list":[{"m":"b@example.com"},"c@example.com"],` +
		`"n":123,"ok":true,"a@example.com":1,"odd key":"d@example.com","nil":null}`)
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`$.list[*]`, `$.list[*].m`, `$.profile.email`, `$["odd key"]`}
	if p := emailPaths(t, got); !slices.Equal(p, want) {
		t.Errorf("paths = %q, want %q", p, want)
	}
	for _, g := range got {
		if g.Rows != 1 || g.Scanned != 1 || g.Column != "doc" {
			t.Errorf("finding = %+v", g)
		}
	}
}

func TestRunReportsAStringAtTheRootOfAJSONColumnAsDollar(t *testing.T) {
	got, err := Run(context.Background(), jsonTable(`"a@example.com"`), piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if p := emailPaths(t, got); !slices.Equal(p, []string{"$"}) {
		t.Errorf("paths = %q", p)
	}
}

func TestRunDoesNotScanNumbersBooleansOrKeys(t *testing.T) {
	f := jsonTable(`{"a@example.com":1,"b":12345,"c":false,"d":null}`, `[1,2,3]`)
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil || len(got) != 0 {
		t.Errorf("findings = %+v, %v", got, err)
	}
}

func TestRunDecodesTheLeafBeforeScanning(t *testing.T) {
	// The address is written with a JSON escape: only the decoded string matches.
	f := jsonTable(`{"m":"a\u0040example.com"}`)
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if p := emailPaths(t, got); !slices.Equal(p, []string{"$.m"}) {
		t.Errorf("paths = %q", p)
	}
}

func TestRunCountsAPathAndRuleOncePerRow(t *testing.T) {
	f := jsonTable(
		`{"l":["a@example.com","b@example.com"],"x":"c@example.com"}`,
		`{"l":["d@example.com"]}`,
		`{"l":[]}`,
		`null`,
	)
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]int64{}
	for _, g := range got {
		if g.Rule == "pii-email" {
			rows[g.Path] = g.Rows
			if g.Scanned != 4 {
				t.Errorf("scanned = %d, want 4 (the JSON null is a value, not NULL)", g.Scanned)
			}
		}
	}
	if len(rows) != 2 || rows["$.l[*]"] != 2 || rows["$.x"] != 1 {
		t.Errorf("rows by path = %v", rows)
	}
}

func TestRunOrdersFindingsByColumnThenPathThenRule(t *testing.T) {
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"b\"\nregex = 'v'\n[[rules]]\nid = \"a\"\nregex = 'v'\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Run(context.Background(), jsonTable(`{"z":"v","a":"v"}`), cfg, []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, g := range got {
		lines = append(lines, g.Path+" "+g.Rule)
	}
	want := []string{"$.a a", "$.a b", "$.z a", "$.z b"}
	if !slices.Equal(lines, want) {
		t.Errorf("order = %v, want %v", lines, want)
	}
}

// manyPaths is a JSON object with n distinct keys that all hold an address.
func manyPaths(n int, prefix string) string {
	var parts []string
	for i := range n {
		parts = append(parts, `"`+prefix+strconv.Itoa(i)+`":"x@example.com"`)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func TestRunPathLimitIsExactlyMaxPaths(t *testing.T) {
	// 100 distinct paths are all reported; 101 collapse into one "*" row.
	got, err := Run(context.Background(), jsonTable(manyPaths(maxPaths, "k")), piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if p := emailPaths(t, got); len(p) != maxPaths || slices.Contains(p, "*") {
		t.Fatalf("at the limit: %d paths, want %d", len(p), maxPaths)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	f := jsonTable(manyPaths(maxPaths+1, "k"), manyPaths(2, "k"), `{"other":"nothing"}`)
	got, err = run(context.Background(), f, piiConfig(t), []string{"shop"}, 0, log)
	if err != nil {
		t.Fatal(err)
	}
	if p := emailPaths(t, got); !slices.Equal(p, []string{"*"}) {
		t.Fatalf("over the limit: paths = %d %q", len(p), p)
	}
	for _, g := range got {
		if g.Rule == "pii-email" && (g.Rows != 2 || g.Scanned != 3) {
			t.Errorf("finding = %+v, want rows 2 (the rows the rule matched) and scanned 3", g)
		}
	}
	out := logs.String()
	for _, want := range []string{"level=WARN", "database=shop", "table=docs", "column=doc", "rule=pii-email"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "example.com") || strings.Contains(out, "$") || strings.Contains(out, "k1") {
		t.Errorf("log holds a value or a path: %s", out)
	}
	if n := strings.Count(out, "level=WARN"); n != 1 {
		t.Errorf("%d warnings, want 1", n)
	}
}

func TestRunPathLimitDoesNotDependOnTheRowOrder(t *testing.T) {
	// The same rows in two orders: the paths of the first row alone are under the
	// limit, the union is over it.
	a, b := manyPaths(60, "a"), manyPaths(60, "b")
	var res [2][]Finding
	for i, rows := range [][]string{{a, b}, {b, a}} {
		got, err := Run(context.Background(), jsonTable(rows...), piiConfig(t), []string{"shop"})
		if err != nil {
			t.Fatal(err)
		}
		res[i] = got
	}
	if !slices.Equal(res[0], res[1]) {
		t.Errorf("order changed the result:\n%+v\n%+v", res[0], res[1])
	}
	if p := emailPaths(t, res[0]); !slices.Equal(p, []string{"*"}) {
		t.Errorf("paths = %d", len(p))
	}
}

func TestRunKeepsOnlyMaxPathsPathsInMemory(t *testing.T) {
	// A column keyed by ids must not grow the state with its rows.
	var rows []string
	for i := range 2000 {
		rows = append(rows, `{"id`+strconv.Itoa(i)+`":"x@example.com"}`)
	}
	got, err := Run(context.Background(), jsonTable(rows...), piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if p := emailPaths(t, got); !slices.Equal(p, []string{"*"}) || got[0].Rows != 2000 {
		t.Errorf("findings = %+v", got)
	}
}

func TestRunLimitIsPerColumnAndRule(t *testing.T) {
	// Another rule on the same column stays under its own limit.
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"all\"\nregex = 'example'\n[[rules]]\nid = \"few\"\nregex = 'k0@'\n"))
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for i := range maxPaths + 5 {
		parts = append(parts, `"k`+strconv.Itoa(i)+`":"k`+strconv.Itoa(i)+`@example.com"`)
	}
	got, err := Run(context.Background(), jsonTable("{"+strings.Join(parts, ",")+"}"), cfg, []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	var all, few []string
	for _, g := range got {
		if g.Rule == "all" {
			all = append(all, g.Path)
		} else {
			few = append(few, g.Path)
		}
	}
	if !slices.Equal(all, []string{"*"}) || !slices.Equal(few, []string{"$.k0"}) {
		t.Errorf("all = %q, few = %q", all, few)
	}
}

func TestRunScansAnInvalidJSONValueAsAWholeString(t *testing.T) {
	// A JSON column holds valid JSON, but a value that is not is not skipped.
	got, err := Run(context.Background(), jsonTable(`{broken a@example.com`), piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "" || got[0].Rows != 1 {
		t.Errorf("findings = %+v", got)
	}
}

func TestRunColumnRuleOnAJSONColumnIsOneFindingWithoutAPath(t *testing.T) {
	// A rule that has only a path flags the column, not a place in the document:
	// it is reported once, with no path, even when the document has no string at
	// all, and it does not fan out into one finding per leaf.
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"by-name\"\npath = '\\.doc$'\n"))
	if err != nil {
		t.Fatal(err)
	}
	f := jsonTable(`{"age":30}`, `{"a":"x","b":"y"}`, `[]`, `{"k":["p","q"]}`)
	got, err := Run(context.Background(), f, cfg, []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "" || got[0].Rows != 4 || got[0].Scanned != 4 {
		t.Errorf("findings = %+v, want one with no path, 4 rows", got)
	}
}

func TestRunColumnRuleAndValueRuleOnAJSONColumn(t *testing.T) {
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"by-name\"\npath = '\\.doc$'\n" +
		"[[rules]]\nid = \"mail\"\nregex = '[a-z]+@example\\.com'\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Run(context.Background(), jsonTable(`{"m":"a@example.com"}`), cfg, []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, g := range got {
		lines = append(lines, g.Rule+" "+g.Path)
	}
	if want := []string{"by-name ", "mail $.m"}; !slices.Equal(lines, want) {
		t.Errorf("findings = %q, want %q", lines, want)
	}
}

func TestRunInvalidJSONDoesNotTakeAPathSlot(t *testing.T) {
	// maxPaths real paths plus a value that is not JSON: no "*", and the value
	// shows up on its own line with no path.
	f := jsonTable(manyPaths(maxPaths, "k"), `{broken a@example.com`, `{broken b@example.com`)
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	p := emailPaths(t, got)
	if len(p) != maxPaths+1 || slices.Contains(p, "*") || p[0] != "" {
		t.Fatalf("%d paths, want %d and the one with no path first", len(p), maxPaths+1)
	}
	for _, g := range got {
		if g.Rule == "pii-email" && g.Path == "" && g.Rows != 2 {
			t.Errorf("finding = %+v, want 2 rows", g)
		}
	}
}

func TestRunScansOtherColumnsAsAWholeValueWithoutAPath(t *testing.T) {
	// A MariaDB JSON column is LONGTEXT, so it is scanned whole as well.
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {{Name: "docs", Columns: cols("doc", "LONGTEXT", "t", "TEXT")}}},
		rows:   map[string][][]sql.RawBytes{"shop.docs": {row(`{"m":"a@example.com"}`, "b@example.com")}},
	}
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil || len(got) != 2 {
		t.Fatalf("findings = %+v, %v", got, err)
	}
	for _, g := range got {
		if g.Path != "" {
			t.Errorf("finding = %+v, want no path", g)
		}
	}
}

func TestRunPathRuleSeesTheColumnPathNotTheLeafPath(t *testing.T) {
	// B-206: the allowlist/rule path stays DB.TABLE.COLUMN for a JSON leaf.
	cfg, err := scan.Parse([]byte("[[rules]]\nid = \"by-path\"\npath = '^shop\\.docs\\.doc$'\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Run(context.Background(), jsonTable(`{"x":"v"}`), cfg, []string{"shop"})
	// The rule saw DB.TABLE.COLUMN, and a rule on the column has no path of its own.
	if err != nil || len(got) != 1 || got[0].Path != "" || got[0].Rows != 1 {
		t.Errorf("findings = %+v, %v", got, err)
	}
}

func sampleFindings() []Finding {
	return []Finding{
		{DB: "shop", Table: "users", Column: "mail", Rule: "pii-email", Rows: 2, Scanned: 3},
		{DB: "shop", Table: "users", Column: "memo", Rule: "pii-email", Path: "$.profile.email", Rows: 1, Scanned: 40},
	}
}

func TestWriteTable(t *testing.T) {
	var b bytes.Buffer
	if err := WriteTable(&b, sampleFindings()); err != nil {
		t.Fatal(err)
	}
	want := "DATABASE  TABLE  COLUMN  PATH             RULE       ROWS  SCANNED\n" +
		"shop      users  mail                     pii-email  2     3\n" +
		"shop      users  memo    $.profile.email  pii-email  1     40\n"
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestWriteTableWithoutFindingsHasTheHeader(t *testing.T) {
	var b bytes.Buffer
	if err := WriteTable(&b, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(b.String()); !strings.HasPrefix(got, "DATABASE") || strings.Count(got, "\n") != 0 {
		t.Errorf("output = %q", b.String())
	}
}

func TestWriteJSONIsOneObjectPerLine(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, sampleFindings()); err != nil {
		t.Fatal(err)
	}
	want := `{"database":"shop","table":"users","column":"mail","path":"","rule":"pii-email","rows":2,"scanned":3}` + "\n" +
		`{"database":"shop","table":"users","column":"memo","path":"$.profile.email","rule":"pii-email","rows":1,"scanned":40}` + "\n"
	if b.String() != want {
		t.Errorf("json:\n%s\nwant:\n%s", b.String(), want)
	}
	var empty bytes.Buffer
	if err := WriteJSON(&empty, nil); err != nil || empty.Len() != 0 {
		t.Errorf("no findings: %q, %v", empty.String(), err)
	}
}

func markedFindings() []Finding {
	f := sampleFindings()
	f[0].Masked = true
	return f
}

func TestWriteTableMaskedAddsTheColumn(t *testing.T) {
	var b bytes.Buffer
	if err := WriteTableMasked(&b, markedFindings()); err != nil {
		t.Fatal(err)
	}
	want := "DATABASE  TABLE  COLUMN  PATH             RULE       ROWS  SCANNED  MASKED\n" +
		"shop      users  mail                     pii-email  2     3        yes\n" +
		"shop      users  memo    $.profile.email  pii-email  1     40       no\n"
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestWriteJSONMaskedAddsTheKey(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSONMasked(&b, markedFindings()); err != nil {
		t.Fatal(err)
	}
	want := `{"database":"shop","table":"users","column":"mail","path":"","rule":"pii-email","rows":2,"scanned":3,"masked":true}` + "\n" +
		`{"database":"shop","table":"users","column":"memo","path":"$.profile.email","rule":"pii-email","rows":1,"scanned":40,"masked":false}` + "\n"
	if b.String() != want {
		t.Errorf("json:\n%s\nwant:\n%s", b.String(), want)
	}
	// Without rules the output is the one it was before B-179, whatever Masked holds.
	var plain bytes.Buffer
	if err := WriteJSON(&plain, markedFindings()); err != nil || strings.Contains(plain.String(), "masked") {
		t.Errorf("WriteJSON = %q, %v", plain.String(), err)
	}
	var tbl bytes.Buffer
	if err := WriteTable(&tbl, markedFindings()); err != nil || strings.Contains(tbl.String(), "MASKED") {
		t.Errorf("WriteTable = %q, %v", tbl.String(), err)
	}
}

type fakeCover map[string]bool

func (f fakeCover) Masked(db, table, column, path string) bool {
	return f[db+"."+table+"."+column+"|"+path]
}

func TestMarkSetsMaskedAndUnmaskedCountsTheOthers(t *testing.T) {
	fs := sampleFindings()
	Mark(fs, fakeCover{"shop.users.memo|$.profile.email": true})
	if n := Unmasked(fs); fs[0].Masked || !fs[1].Masked || n != 1 {
		t.Errorf("findings = %+v, unmasked = %d", fs, n)
	}
	if n := Unmasked(nil); n != 0 {
		t.Errorf("unmasked of nothing = %d", n)
	}
}

func TestOutputNeverHoldsTheValue(t *testing.T) {
	const secret = "alice.secret@example.com"
	f := &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {{Name: "users", Columns: cols("mail", "VARCHAR")}}},
		rows:   map[string][][]sql.RawBytes{"shop.users": {row(secret)}},
	}
	got, err := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	if err != nil || len(got) != 1 {
		t.Fatalf("findings = %+v, %v", got, err)
	}
	var b bytes.Buffer
	_ = WriteTable(&b, got)
	_ = WriteJSON(&b, got)
	if strings.Contains(b.String(), "alice") || strings.Contains(b.String(), "example.com") {
		t.Errorf("output holds the value: %s", b.String())
	}
}

func sampleFake() *fakeReader {
	var rows [][]sql.RawBytes
	for i := range 200 {
		rows = append(rows, row(strconv.Itoa(i), "u"+strconv.Itoa(i)+"@example.com", "blob"))
	}
	return &fakeReader{
		tables: map[string][]source.TableInfo{"shop": {
			{Name: "users", OrderBy: []string{"id"}, Columns: cols("id", "INT", "mail", "VARCHAR", "raw", "BLOB")},
			{Name: "nokey", Columns: cols("mail", "VARCHAR", "raw", "BLOB")},
			{Name: "blobkey", OrderBy: []string{"raw"}, Columns: cols("mail", "VARCHAR", "raw", "BLOB")},
			{Name: "halfkey", OrderBy: []string{"id", "raw"}, Columns: cols("id", "INT", "mail", "VARCHAR", "raw", "BLOB")},
		}},
		rows: map[string][][]sql.RawBytes{"shop.users": rows, "shop.nokey": nil, "shop.blobkey": nil, "shop.halfkey": nil},
	}
}

func TestRunSampleReadsAShareAndMarksTheFindings(t *testing.T) {
	var runs [2][]Finding
	for i := range runs {
		f := sampleFake()
		got, err := run(context.Background(), f, piiConfig(t), []string{"shop"}, 25, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		runs[i] = got
		if s := f.samples["shop.users"]; s.Percent != 25 || strings.Join(s.By, ",") != "id" {
			t.Errorf("users sample = %+v, want 25%% by id", s)
		}
		if s := f.samples["shop.nokey"]; strings.Join(s.By, ",") != "mail" {
			t.Errorf("nokey sample = %+v, want by the columns read", s)
		}
		if s := f.samples["shop.blobkey"]; strings.Join(s.By, ",") != "mail" {
			t.Errorf("blobkey sample = %+v, want the BLOB left out of the key", s)
		}
	}
	if !reflect.DeepEqual(runs[0], runs[1]) {
		t.Errorf("two runs differ: %v vs %v", runs[0], runs[1])
	}
	if len(runs[0]) != 1 {
		t.Fatalf("findings = %v", runs[0])
	}
	g := runs[0][0]
	if g.SamplePercent != 25 || g.Scanned == 0 || g.Scanned >= 200 || g.Rows != g.Scanned {
		t.Errorf("finding = %+v, want a sample of the 200 rows marked 25", g)
	}
}

func TestRunWithoutASampleReadsEveryRowAndLeavesNoMark(t *testing.T) {
	for _, p := range []int{0, 100} {
		f := sampleFake()
		got, err := run(context.Background(), f, piiConfig(t), []string{"shop"}, p, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		if s := f.samples["shop.users"]; s.Percent != 0 || len(s.By) != 0 {
			t.Errorf("percent %d: sample = %+v, want none", p, s)
		}
		if len(got) != 1 || got[0].Scanned != 200 {
			t.Errorf("percent %d: findings = %+v", p, got)
		}
	}
	var b strings.Builder
	f := sampleFake()
	got, _ := Run(context.Background(), f, piiConfig(t), []string{"shop"})
	_ = WriteJSON(&b, got)
	if strings.Contains(b.String(), "sample_percent") {
		t.Errorf("JSON of a full scan has sample_percent: %s", b.String())
	}
}

func TestWriteJSONSampledHasSamplePercent(t *testing.T) {
	var b strings.Builder
	fs := []Finding{{DB: "d", Table: "t", Column: "c", Rule: "r", Rows: 1, Scanned: 2, SamplePercent: 10}}
	if err := WriteJSON(&b, fs); err != nil {
		t.Fatal(err)
	}
	if want := `{"database":"d","table":"t","column":"c","path":"","rule":"r","rows":1,"scanned":2,"sample_percent":10}` + "\n"; b.String() != want {
		t.Errorf("JSON = %q, want %q", b.String(), want)
	}
}

func TestRunFindsURLHostsInEveryLeafOfAJSONColumn(t *testing.T) {
	c, err := scan.WithBuiltin("urls")
	if err != nil {
		t.Fatal(err)
	}
	f := jsonTable(`{"hook":"https://a.prod.com/x","list":["http://b.prod.com",{"u":"https://c.prod.com"}],"ok":"http://localhost/"}`)
	got, err := Run(context.Background(), f, c, []string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, g := range got {
		if g.Rule == "url-non-test-host" {
			paths = append(paths, g.Path)
		}
	}
	want := []string{`$.hook`, `$.list[*]`, `$.list[*].u`}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %q, want %q", paths, want)
	}
}
