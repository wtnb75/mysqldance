package dump

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/gitgen"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/writer"
)

// dumpJSONL dumps dbs with the JSON Lines writer and returns what was logged.
func (e *env) dumpJSONL(t *testing.T, dir string, data datafile.Options, dbs ...string) string {
	t.Helper()
	return e.dumpJSONLWith(t, dir, Options{Writer: writer.NewJSONL(data)}, dbs...)
}

// dumpJSONLWith runs opt with the JSON Lines writer (unless opt.Writer is set)
// and returns what was logged.
func (e *env) dumpJSONLWith(t *testing.T, dir string, opt Options, dbs ...string) string {
	t.Helper()
	var log bytes.Buffer
	opt.Source, opt.DBs, opt.OutDir, opt.Log = e.cfg, dbs, dir, testLogger(&log)
	if opt.Writer == nil {
		opt.Writer = writer.NewJSONL(datafile.Options{})
	}
	if err := Run(context.Background(), opt); err != nil {
		t.Fatalf("Run(%v): %v", dbs, err)
	}
	return log.String()
}

// --summary works with the JSON Lines writer and with --compress gzip, its
// table counts are those of the SQL output for the same change, and --summary
// does not change the output files (B-301).
func TestJSONLRunSummary(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE a (id INT PRIMARY KEY)", "CREATE TABLE b (id INT PRIMARY KEY)",
		"INSERT INTO a VALUES (1),(2),(3)", "INSERT INTO b VALUES (1)",
	)
	run := func(dir string, gzip, summary bool) Summary {
		t.Helper()
		opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&strings.Builder{}), Gzip: gzip}
		var got Summary
		if summary {
			opt.Summary = func(s Summary) { got = s }
		}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatal(err)
		}
		return got
	}
	jsonl := func(dir string, gzip, summary bool) Summary {
		t.Helper()
		opt := Options{Gzip: gzip}
		var got Summary
		if summary {
			opt.Summary = func(s Summary) { got = s }
		}
		e.dumpJSONLWith(t, dir, opt, db)
		return got
	}
	plainDir := filepath.Join(t.TempDir(), "plain")
	plainNoSummary := filepath.Join(t.TempDir(), "plain-nosummary")
	gzDir := filepath.Join(t.TempDir(), "gz")
	gzNoSummary := filepath.Join(t.TempDir(), "gz-nosummary")
	sqlDir := filepath.Join(t.TempDir(), "sql")
	for _, d := range []struct {
		dir  string
		gzip bool
	}{{plainDir, false}, {plainNoSummary, false}, {gzDir, true}, {gzNoSummary, true}} {
		jsonl(d.dir, d.gzip, true)
	}
	run(sqlDir, false, true)

	e.exec(t, "INSERT INTO a VALUES (4)", "DELETE FROM b")
	plainSum := jsonl(plainDir, false, true)
	gzSum := jsonl(gzDir, true, true)
	jsonl(plainNoSummary, false, false)
	jsonl(gzNoSummary, true, false)
	sqlSum := run(sqlDir, false, true)

	if !reflect.DeepEqual(plainSum, gzSum) {
		t.Errorf("gzip summary differs from uncompressed:\ngzip  %+v\nplain %+v", gzSum, plainSum)
	}
	if plain, noSummary := readFiles(t, plainDir), readFiles(t, plainNoSummary); !reflect.DeepEqual(plain, noSummary) {
		t.Error("the files of a plain JSON Lines run differ with and without --summary")
	}
	if gz, noSummary := readFiles(t, gzDir), readFiles(t, gzNoSummary); !reflect.DeepEqual(gz, noSummary) {
		t.Error("the files of a gzip JSON Lines run differ with and without --summary")
	}

	units := map[string]UnitSummary{}
	for _, u := range plainSum.Units {
		units[string(u.Kind)+"/"+u.Table] = u
	}
	if u := units[string(naming.KindSchemaJSON)+"/"]; u.Status != StatusUnchanged {
		t.Errorf("schema.json unit = %+v, want unchanged", u)
	}
	want := map[string][3]any{
		"a": {StatusChanged, int64(1), int64(0)},
		"b": {StatusChanged, int64(0), int64(1)},
	}
	sqlCounts := map[string][3]any{}
	for _, u := range sqlSum.Units {
		if u.Kind == naming.KindData {
			sqlCounts[u.Table] = [3]any{u.Status, u.Added, u.Removed}
		}
	}
	for table, w := range want {
		u, ok := units[string(naming.KindDataJSONL)+"/"+table]
		if !ok {
			t.Errorf("no data-jsonl unit for table %s: %+v", table, plainSum.Units)
			continue
		}
		if got := [3]any{u.Status, u.Added, u.Removed}; got != w {
			t.Errorf("table %s: JSON Lines = %v, want %v", table, got, w)
		}
		if got := sqlCounts[table]; got != w {
			t.Errorf("table %s: SQL = %v, JSON Lines = %v; want the same counts", table, got, w)
		}
	}
}

// planFiles gives the JSON Lines writer <db>.00-schema.json and
// <db>.10-data.<table>.jsonl names.
func TestJSONLPlanFiles(t *testing.T) {
	opt := Options{OutDir: t.TempDir(), Log: testLogger(&bytes.Buffer{}), Writer: writer.NewJSONL(datafile.Options{})}
	sc := writer.Schema{DB: "d", Tables: []source.TableInfo{{Name: "a"}, {Name: "b"}}}
	plan, err := planFiles(opt, "d", sc, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.SchemaFile(), "d.00-schema.json"; got != want {
		t.Errorf("SchemaFile = %q, want %q", got, want)
	}
	if got, want := plan.DataFile("a"), "d.10-data.a.jsonl"; got != want {
		t.Errorf("DataFile = %q, want %q", got, want)
	}
	if got, want := plan.DataFileParts("b", 2), []string{"d.10-data.b.0001.jsonl", "d.10-data.b.0002.jsonl"}; !reflect.DeepEqual(got, want) {
		t.Errorf("DataFileParts = %q, want %q", got, want)
	}
}

// --format jsonl writes <db>.00-schema.json and <db>.10-data.<table>.jsonl with
// the values in the documented format, and the same data gives the same bytes.
func TestJSONLOutputFilesAndValues(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE items (id INT PRIMARY KEY, s VARCHAR(100), empty_s VARCHAR(10) NULL,"+
			" b VARBINARY(8), d DECIMAL(30,10), big BIGINT UNSIGNED NOT NULL, f FLOAT, dt DATETIME(6),"+
			" bits BIT(8), y YEAR, zf INT(8) UNSIGNED ZEROFILL, nul INT NULL) DEFAULT CHARSET=utf8mb4",
		"INSERT INTO items VALUES (1, 'line1\\nline2\\t\"q\" 日本 😀', '', X'DEADBEEF',"+
			" 12345678901234567890.1234567890, 18446744073709551615, 0.1, '2024-01-02 03:04:05.123456', b'10100101', 2024, 5, NULL)",
		"INSERT INTO items VALUES (2, NULL, NULL, X'', -0.05, 0, -2.5,"+
			" '1000-01-01 00:00:00.000000', b'0', 1901, 0, 7)",
	)
	dir := t.TempDir()
	e.dumpJSONL(t, dir, datafile.Options{}, db)
	files := readFiles(t, dir)
	plan := naming.NewPlanWith(db, []string{"items"}, naming.PlanOptions{JSONL: true})
	schemaName, dataName := plan.SchemaFile(), plan.DataFile("items")
	if len(files) != 2 || files[schemaName] == "" || files[dataName] == "" {
		t.Fatalf("got files %v, want %s and %s", keys(files), schemaName, dataName)
	}
	for name := range files {
		if strings.HasSuffix(name, ".sql") {
			t.Errorf("JSON Lines output contains SQL file %s", name)
		}
	}

	var doc struct {
		Database string `json:"database"`
		Tables   []struct {
			Name    string `json:"name"`
			Columns []struct {
				Name     string `json:"name"`
				Type     string `json:"type"`
				Nullable bool   `json:"nullable"`
				Charset  string `json:"charset"`
				Format   string `json:"format"`
			} `json:"columns"`
		} `json:"tables"`
	}
	if err := json.Unmarshal([]byte(files[schemaName]), &doc); err != nil {
		t.Fatalf("schema.json: %v\n%s", err, files[schemaName])
	}
	if doc.Database != db || len(doc.Tables) != 1 || doc.Tables[0].Name != "items" {
		t.Fatalf("schema.json = %s", files[schemaName])
	}
	wantFormat := map[string]string{
		"id": "number", "s": "string", "empty_s": "string", "b": "hex-string", "d": "decimal-string",
		"big": "decimal-string", "f": "number", "dt": "date-time", "bits": "decimal-string",
		"y": "number", "zf": "number", "nul": "number",
	}
	formatOf := map[string]string{}
	for _, c := range doc.Tables[0].Columns {
		formatOf[c.Name] = c.Format
	}
	for name, want := range wantFormat {
		if formatOf[name] != want {
			t.Errorf("column %s format = %q, want %q", name, formatOf[name], want)
		}
	}
	for _, c := range doc.Tables[0].Columns {
		switch c.Name {
		case "s":
			if !c.Nullable || c.Charset != "utf8mb4" || !strings.HasPrefix(c.Type, "varchar(100)") {
				t.Errorf("column s = %+v", c)
			}
		case "big":
			if c.Nullable || c.Type != "bigint unsigned" {
				t.Errorf("column big = %+v", c)
			}
		}
	}

	lines := strings.Split(strings.TrimSuffix(files[dataName], "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d data lines, want 2:\n%s", len(lines), files[dataName])
	}
	rows := make([]map[string]any, 2)
	for i, line := range lines {
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&rows[i]); err != nil {
			t.Fatalf("line %d is not JSON: %v\n%s", i+1, err, line)
		}
	}
	str := func(row map[string]any, key string) string {
		v, ok := row[key].(string)
		if !ok {
			t.Fatalf("row key %s = %#v, want a string", key, row[key])
		}
		return v
	}
	num := func(row map[string]any, key string) string {
		v, ok := row[key].(json.Number)
		if !ok {
			t.Fatalf("row key %s = %#v, want a JSON number", key, row[key])
		}
		return v.String()
	}
	r1, r2 := rows[0], rows[1]
	if got := str(r1, "s"); got != "line1\nline2\t\"q\" 日本 😀" {
		t.Errorf("row 1 s = %q", got)
	}
	if got := str(r1, "empty_s"); got != "" {
		t.Errorf("row 1 empty_s = %q, want an empty string", got)
	}
	if got := str(r1, "b"); got != "DEADBEEF" {
		t.Errorf("row 1 b = %q", got)
	}
	if got := str(r1, "d"); got != "12345678901234567890.1234567890" {
		t.Errorf("row 1 d = %q", got)
	}
	if got := str(r1, "big"); got != "18446744073709551615" {
		t.Errorf("row 1 big = %q", got)
	}
	if got := num(r1, "f"); got != "0.1" {
		t.Errorf("row 1 f = %q", got)
	}
	if got := str(r1, "dt"); got != "2024-01-02 03:04:05.123456" {
		t.Errorf("row 1 dt = %q", got)
	}
	if got := str(r1, "bits"); got != "165" {
		t.Errorf("row 1 bits = %q", got)
	}
	if got := num(r1, "y"); got != "2024" || num(r1, "id") != "1" {
		t.Errorf("row 1 y = %q, id = %q", num(r1, "y"), num(r1, "id"))
	}
	if got := num(r1, "zf"); got != "5" {
		t.Errorf("row 1 zerofill = %q, want 5", got)
	}
	if v, ok := r1["nul"]; !ok || v != nil {
		t.Errorf("row 1 nul = %#v, want null", v)
	}
	if r2["s"] != nil || r2["empty_s"] != nil {
		t.Errorf("row 2 NULL columns = %#v, %#v; want null", r2["s"], r2["empty_s"])
	}
	if got := str(r2, "b"); got != "" {
		t.Errorf("row 2 empty blob = %q, want an empty string", got)
	}
	if got := str(r2, "d"); got != "-0.0500000000" {
		t.Errorf("row 2 d = %q", got)
	}
	if got := num(r2, "f"); got != "-2.5" {
		t.Errorf("row 2 f = %q", got)
	}
	if got := str(r2, "bits"); got != "0" {
		t.Errorf("row 2 bits = %q", got)
	}
	if got := num(r2, "zf"); got != "0" {
		t.Errorf("row 2 zerofill = %q, want 0", got)
	}
	if got := num(r2, "nul"); got != "7" {
		t.Errorf("row 2 nul = %q", got)
	}

	// The same data gives the same bytes.
	dir2 := t.TempDir()
	e.dumpJSONL(t, dir2, datafile.Options{}, db)
	if got := readFiles(t, dir2); !reflect.DeepEqual(got, files) {
		t.Errorf("two dumps of the same data differ")
	}
}

// --latin1-as with --format jsonl decodes the named columns to UTF-8 in the
// data files and declares them utf8mb4 in schema.json; the column not named
// keeps its latin1 charset.
func TestJSONLLatin1AsDecodesValuesAndSchema(t *testing.T) {
	e := newEnv(t)
	db := e.latin1EncodingsFixture(t)
	dir := t.TempDir()
	if err := Run(context.Background(), Options{
		Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&bytes.Buffer{}),
		Writer:   writer.NewJSONL(datafile.Options{}),
		Latin1As: []string{db + ".t.cp=cp932", db + ".t.eu=eucjp"},
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	files := readFiles(t, dir)
	plan := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true})

	var doc struct {
		Tables []struct {
			Columns []struct {
				Name    string `json:"name"`
				Charset string `json:"charset"`
			} `json:"columns"`
		} `json:"tables"`
	}
	if err := json.Unmarshal([]byte(files[plan.SchemaFile()]), &doc); err != nil {
		t.Fatalf("schema.json: %v\n%s", err, files[plan.SchemaFile()])
	}
	if len(doc.Tables) != 1 {
		t.Fatalf("schema.json tables = %+v, want 1 table", doc.Tables)
	}
	var charsets []string
	for _, c := range doc.Tables[0].Columns {
		charsets = append(charsets, c.Name+","+c.Charset)
	}
	if want := []string{"id,", "cp,utf8mb4", "eu,utf8mb4", "plain,latin1"}; !reflect.DeepEqual(charsets, want) {
		t.Errorf("schema.json charsets = %q, want %q", charsets, want)
	}

	lines := strings.Split(strings.TrimSuffix(files[plan.DataFile("t")], "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("got %d data lines, want 5:\n%s", len(lines), files[plan.DataFile("t")])
	}
	want := []struct {
		cp, eu any
	}{
		{"日本語のテキスト", "日本語のテキスト"},
		{"①②③㈱㌔", "ﾃｽﾄ"},
		{"髙﨑", nil},
		{"～", nil},
		{nil, nil},
	}
	for i, line := range lines {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("line %d is not JSON: %v\n%s", i+1, err, line)
		}
		if row["cp"] != want[i].cp || row["eu"] != want[i].eu {
			t.Errorf("row %d cp, eu = %#v, %#v; want %#v, %#v", i+1, row["cp"], row["eu"], want[i].cp, want[i].eu)
		}
	}
}

// --rows-per-file splits the jsonl files and numbers them like the SQL files,
// and --jobs does not change the output.
func TestJSONLRowsPerFileAndJobs(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))")
	for i := range 100 {
		e.exec(t, "INSERT INTO t VALUES ("+itoa(i)+", 'row"+itoa(i)+"')")
	}
	dir := t.TempDir()
	e.dumpJSONL(t, dir, datafile.Options{RowsPerFile: 7}, db)
	files := readFiles(t, dir)
	plan := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true})
	var parts []string
	for name := range files {
		if name != plan.SchemaFile() {
			parts = append(parts, name)
		}
	}
	slices.Sort(parts)
	if len(parts) < 2 {
		t.Fatalf("got %d jsonl data files of t, want several: %v", len(parts), keys(files))
	}
	for _, p := range parts {
		if !strings.HasPrefix(p, db+".10-data.t.") || !strings.HasSuffix(p, ".jsonl") {
			t.Errorf("unexpected data file name %s", p)
		}
	}
	// Every row appears once, in key order, across the part files.
	next := 0
	for _, p := range parts {
		for line := range strings.SplitSeq(strings.TrimSuffix(files[p], "\n"), "\n") {
			if line == "" {
				continue
			}
			var row map[string]any
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatalf("file %s: %v", p, err)
			}
			id := int(row["id"].(float64))
			if id != next {
				t.Errorf("row id %d in %s, want %d", id, p, next)
			}
			next++
		}
	}
	if next != 100 {
		t.Errorf("read %d rows of t, want 100", next)
	}

	// The same data with 2 jobs gives the same files.
	dir2 := t.TempDir()
	cfg := e.cfg
	cfg.Jobs = 2
	var log bytes.Buffer
	if err := Run(context.Background(), Options{
		Source: cfg, DBs: []string{db}, OutDir: dir2, Log: testLogger(&log),
		Writer: writer.NewJSONL(datafile.Options{RowsPerFile: 7}),
	}); err != nil {
		t.Fatalf("Run with jobs 2: %v", err)
	}
	if got := readFiles(t, dir2); !reflect.DeepEqual(got, files) {
		t.Errorf("the output with 2 jobs differs from the serial output")
	}
}

// Switching between --format sql and --format jsonl deletes the files of the
// other format.
func TestJSONLStaleFilesSwitchedFormats(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1,'a')")
	dir := t.TempDir()
	e.dump(t, dir, db)
	sqlFiles := readFiles(t, dir)
	e.dumpJSONL(t, dir, datafile.Options{}, db)
	jsonlFiles := readFiles(t, dir)
	for name := range jsonlFiles {
		if strings.HasSuffix(name, ".sql") {
			t.Errorf("after switching to jsonl, the SQL file %s remains", name)
		}
	}
	for name := range sqlFiles {
		if _, ok := jsonlFiles[name]; ok {
			t.Errorf("the SQL file %s remains after switching to jsonl", name)
		}
	}
	e.dump(t, dir, db)
	back := readFiles(t, dir)
	if !reflect.DeepEqual(back, sqlFiles) {
		t.Errorf("switching back to SQL left files %v, want %v", keys(back), keys(sqlFiles))
	}
}

// A value with bytes its character set has no character for stops a JSON Lines
// dump with an error that names the table, the column and the character set,
// never the value, and leaves the previous dump in place.
func TestJSONLValueWithUnassignedBytesStops(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET cp932)",
		"INSERT INTO t VALUES (1, 'a')",
	)
	dir := t.TempDir()
	e.dumpJSONL(t, dir, datafile.Options{}, db)
	before := readFiles(t, dir)
	e.exec(t, "INSERT INTO t VALUES (2, _cp932 X'8540')")
	err := Run(context.Background(), Options{
		Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&bytes.Buffer{}),
		Writer: writer.NewJSONL(datafile.Options{}),
	})
	if err == nil {
		t.Fatal("a value with bytes of its character set was accepted")
	}
	for _, want := range []string{`table "` + db + `.t"`, `column "v"`, "cp932"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(strings.ToUpper(err.Error()), "8540") {
		t.Errorf("error carries the bytes: %v", err)
	}
	if got := readFiles(t, dir); !reflect.DeepEqual(got, before) {
		t.Errorf("a failed JSON Lines dump changed the output directory")
	}
}

// Views are not output with JSON Lines, with a warning.
func TestJSONLWarnsViews(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY)", "CREATE VIEW v AS SELECT id FROM t")
	log := e.dumpJSONL(t, t.TempDir(), datafile.Options{}, db)
	if !strings.Contains(log, "view `v` is not output with --format jsonl") {
		t.Errorf("the log does not warn about the view:\n%s", log)
	}
}

// --format jsonl records generations with --git-commit like the SQL output.
func TestJSONLWithGitCommit(t *testing.T) {
	isolateGit(t)
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1,'a')")
	dir := filepath.Join(t.TempDir(), "out")
	var log bytes.Buffer
	err := Run(context.Background(), Options{
		Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log),
		Writer: writer.NewJSONL(datafile.Options{}),
		Git:    &gitgen.Options{Now: fixedNow("2026-12-28T03:00:00Z")},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(log.String(), "git generation committed") {
		t.Errorf("no generation record in the log:\n%s", log.String())
	}
	if got := runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads"); got != "daily/2026-12-28" {
		t.Fatalf("branches = %q", got)
	}
	tree := strings.Fields(runGit(t, dir, "ls-tree", "--name-only", "HEAD"))
	want := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true})
	if len(tree) != 2 || !strings.Contains(strings.Join(tree, ","), want.SchemaFile()) ||
		!strings.Contains(strings.Join(tree, ","), want.DataFile("t")) {
		t.Errorf("tree holds %v, want %s and %s", tree, want.SchemaFile(), want.DataFile("t"))
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Errorf("no git repository: %v", err)
	}
}

// --format jsonl --compress gzip writes <db>.00-schema.json.gz and
// <db>.10-data.<table>[.NNNN].jsonl.gz whose decompressed contents are the
// plain output, byte for byte (B-300).
func TestJSONLGzipMatchesPlainDump(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))",
		"INSERT INTO t VALUES (1, 'a'), (2, 'b'), (3, 'c'), (4, 'd'), (5, 'e'), (6, 'f')")
	data := datafile.Options{RowsPerFile: 2}
	plainDir, gzDir := t.TempDir(), t.TempDir()
	e.dumpJSONLWith(t, plainDir, Options{Writer: writer.NewJSONL(data)}, db)
	plain := readFiles(t, plainDir)
	e.dumpJSONLWith(t, gzDir, Options{Gzip: true, Writer: writer.NewJSONL(data)}, db)
	gz := readFiles(t, gzDir)

	plan := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true, Gzip: true})
	if _, ok := gz[plan.SchemaFile()]; !ok {
		t.Errorf("schema file %s is missing: %q", plan.SchemaFile(), sortedNames(gz))
	}
	if want := db + ".00-schema.json.gz"; plan.SchemaFile() != want {
		t.Errorf("schema file = %q, want %q", plan.SchemaFile(), want)
	}
	var wantNames []string
	for _, name := range sortedNames(plain) {
		wantNames = append(wantNames, name+".gz")
	}
	if got := sortedNames(gz); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("gzip files = %q, want %q", got, wantNames)
	}
	for name, body := range gz {
		base := strings.TrimSuffix(name, ".gz")
		if !strings.HasSuffix(base, ".json") && !strings.HasSuffix(base, ".jsonl") {
			t.Errorf("compressed file %s does not have a JSON Lines name", name)
		}
		if got := gunzipBytes(t, []byte(body)); got != plain[base] {
			t.Errorf("%s does not decompress to the plain file:\n%q", name, got)
		}
	}

	again := t.TempDir()
	e.dumpJSONLWith(t, again, Options{Gzip: true, Writer: writer.NewJSONL(data)}, db)
	if got := readFiles(t, again); !reflect.DeepEqual(got, gz) {
		t.Error("two gzip JSON Lines dumps of the same data differ")
	}
}

// --format jsonl --archive tar writes one uncompressed tar holding the plain
// JSON Lines names and contents (B-300).
func TestJSONLArchiveDump(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1, 'a'), (2, 'b')")
	data := datafile.Options{RowsPerFile: 1}
	plain := t.TempDir()
	e.dumpJSONLWith(t, plain, Options{Writer: writer.NewJSONL(data)}, db)
	want := readFiles(t, plain)

	dir := t.TempDir()
	path := filepath.Join(dir, "dump.tar")
	opt := Options{Archive: true, Writer: writer.NewJSONL(data)}
	e.dumpJSONLWith(t, path, opt, db)
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, entry := range readTar(t, path) {
		if strings.HasSuffix(entry.hdr.Name, ".gz") {
			t.Errorf("archive entry %s is compressed", entry.hdr.Name)
		}
		got[entry.hdr.Name] = entry.body
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("archive differs from the directory output:\n got %q\nwant %q", sortedNames(got), sortedNames(want))
	}
	e.dumpJSONLWith(t, path, opt, db)
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two JSON Lines archive dumps of the same data differ")
	}
	if names := dirEntries(t, dir); !reflect.DeepEqual(names, []string{"dump.tar", "dump.tar.lock"}) {
		t.Errorf("the directory holds %q", names)
	}
}

// Switching --compress and --format in one directory removes the files of the
// earlier names (B-300).
func TestJSONLStaleFilesSwitchedFormatAndCompression(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1, 'a')")
	dir := t.TempDir()
	jsonl := func(gz bool) {
		e.dumpJSONLWith(t, dir, Options{Gzip: gz}, db)
	}
	sql := func(gz bool) {
		var log bytes.Buffer
		if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Gzip: gz, Log: testLogger(&log)}); err != nil {
			t.Fatalf("SQL dump (gzip %v): %v", gz, err)
		}
	}
	only := func(files map[string]string, wantJSON, wantGz bool) {
		t.Helper()
		for name := range files {
			isSQL := strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".sql.gz")
			if wantJSON == isSQL {
				t.Errorf("unexpected file %s in the directory", name)
			}
			if isGz := naming.IsCompressed(name); isGz != wantGz {
				t.Errorf("file %s has compressed=%v, want %v", name, isGz, wantGz)
			}
		}
	}

	jsonl(false)
	plain := readFiles(t, dir)
	only(plain, true, false)
	jsonl(true)
	gz := readFiles(t, dir)
	only(gz, true, true)
	var wantGz []string
	for _, n := range sortedNames(plain) {
		wantGz = append(wantGz, n+".gz")
	}
	if got := sortedNames(gz); !reflect.DeepEqual(got, wantGz) {
		t.Errorf("after switching to gzip, files = %q, want %q", got, wantGz)
	}
	sql(false)
	only(readFiles(t, dir), false, false)
	sql(true)
	only(readFiles(t, dir), false, true)
	jsonl(true)
	back := readFiles(t, dir)
	only(back, true, true)
	if !reflect.DeepEqual(back, gz) {
		t.Errorf("after switching back to gzip JSON Lines, files = %q", sortedNames(back))
	}
	jsonl(false)
	if got := readFiles(t, dir); !reflect.DeepEqual(got, plain) {
		t.Errorf("after switching back to plain JSON Lines, files = %q", sortedNames(got))
	}
}

// A long table name gives names within the limit with gzip too, and two dumps
// of the same data are identical (B-300).
func TestJSONLGzipLongTableNameIsWithinLimitAndDeterministic(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	table := strings.Repeat("表", 40) // 40 characters, 360 escaped bytes
	q := "`" + table + "`"
	e.exec(t,
		"CREATE TABLE "+q+" (id INT PRIMARY KEY, s VARCHAR(20))",
		"INSERT INTO "+q+" VALUES (1, 'a'), (2, 'b')",
	)
	data := datafile.Options{RowsPerFile: 1}
	plan := naming.NewPlanWith(db, []string{table}, naming.PlanOptions{JSONL: true, Gzip: true})
	if !plan.TableShortened(table, 2) {
		t.Fatal("the table part was not shortened; the test does not cover it")
	}
	dir1, dir2 := t.TempDir(), t.TempDir()
	e.dumpJSONLWith(t, dir1, Options{Gzip: true, Writer: writer.NewJSONL(data)}, db)
	e.dumpJSONLWith(t, dir2, Options{Gzip: true, Writer: writer.NewJSONL(data)}, db)
	files := readFiles(t, dir1)
	if got := readFiles(t, dir2); !reflect.DeepEqual(got, files) {
		t.Error("two gzip JSON Lines dumps of the same data differ")
	}
	if len(files) < 3 {
		t.Fatalf("got %d files, want a schema file and split data files: %q", len(files), sortedNames(files))
	}
	for name := range files {
		if len(name) > naming.MaxFileNameBytes {
			t.Errorf("%q is %d bytes, over the %d-byte limit", name, len(name), naming.MaxFileNameBytes)
		}
		if !strings.HasSuffix(name, ".jsonl.gz") && !strings.HasSuffix(name, ".json.gz") {
			t.Errorf("%q is not a gzip JSON Lines name", name)
		}
	}
	if _, ok := files[plan.SchemaFile()]; !ok {
		t.Errorf("schema file %s is missing: %q", plan.SchemaFile(), sortedNames(files))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
