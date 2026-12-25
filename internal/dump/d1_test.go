package dump

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// dumpD1 dumps dbs with the D1 writer and returns what was logged.
func (e *env) dumpD1(t *testing.T, dir string, data datafile.Options, dbs ...string) string {
	t.Helper()
	var log bytes.Buffer
	err := Run(context.Background(), Options{
		Source: e.cfg, DBs: dbs, OutDir: dir, Log: testLogger(&log), Writer: writer.NewD1(data),
	})
	if err != nil {
		t.Fatalf("Run(%v): %v", dbs, err)
	}
	return log.String()
}

// TestD1SingleFileFormatAndRows: --target d1 writes one <db>.d1.sql with the
// PRAGMA, then the SQLite schema, then the INSERTs of every table in table-name
// order, with no BEGIN, COMMIT or PRAGMA foreign_keys; it restores into SQLite
// with the same rows.
func TestD1SingleFileFormatAndRows(t *testing.T) {
	e := newEnv(t)
	db := sqliteFixture(t, e)
	dir := t.TempDir()
	e.dumpD1(t, dir, datafile.Options{RowsPerInsert: 2}, db)
	files := readFiles(t, dir)
	name := naming.D1File(db)
	if len(files) != 1 {
		t.Fatalf("got %d files %v, want only %s", len(files), keys(files), name)
	}
	text, ok := files[name]
	if !ok {
		t.Fatalf("no %s in %v", name, keys(files))
	}
	if !strings.HasPrefix(text, "PRAGMA defer_foreign_keys=on;\n") {
		t.Errorf("file does not start with PRAGMA defer_foreign_keys=on.; got %.80q", text)
	}
	for _, banned := range []string{"BEGIN;", "COMMIT;", "PRAGMA foreign_keys"} {
		if strings.Contains(text, banned) {
			t.Errorf("file contains %q", banned)
		}
	}
	// Tables are child, empty_t, gen, nokey and parent in name order; each
	// table's INSERTs come after its CREATE TABLE and before the next table's.
	child := strings.Index(text, "INSERT INTO `child`")
	parent := strings.Index(text, "INSERT INTO `parent`")
	createChild := strings.Index(text, "CREATE TABLE `child`")
	if child < 0 || parent < 0 || child > parent {
		t.Errorf("INSERTs are not in table-name order (child at %d, parent at %d)", child, parent)
	}
	if createChild < 0 || createChild > child {
		t.Errorf("the schema is not before the INSERTs (child CREATE at %d, INSERT at %d)", createChild, child)
	}
	// The single file restores into SQLite with every row the same as MySQL.
	lite := restoreSQLite(t, dir)
	compareSQLiteRows(t, e, db, lite)
}

// TestD1PlanFilesIgnoresTableNames: a single-file writer has no per-table file
// name, so a long table name must not shorten the database part or log the
// shortening warning. The only file of the database still fits in 255 bytes.
func TestD1PlanFilesIgnoresTableNames(t *testing.T) {
	db := strings.Repeat("日", 20)    // 180 escaped bytes
	table := strings.Repeat("本", 10) // 90 escaped bytes; with db over the limit for a data file
	var log bytes.Buffer
	opt := Options{OutDir: t.TempDir(), Log: testLogger(&log), Writer: writer.NewD1(datafile.Options{})}
	sc := d1Schema(table)
	sc.DB = db
	plan, err := planFiles(opt, db, sc, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.DBShortened() {
		t.Errorf("the database part was shortened although the only file is %d bytes", len(plan.SingleFile(".d1.sql")))
	}
	if got, want := plan.SingleFile(".d1.sql"), naming.EscapeName(db)+".d1.sql"; got != want {
		t.Errorf("single file = %q, want %q", got, want)
	} else if len(got) > naming.MaxFileNameBytes {
		t.Errorf("%d bytes, want at most %d", len(got), naming.MaxFileNameBytes)
	}
	if log.Len() != 0 {
		t.Errorf("unexpected log: %s", log.String())
	}
}

// TestD1DeterministicAcrossJobs: the one file is byte-for-byte the same with
// --jobs 1 and --jobs 4, and for two runs of the same data.
func TestD1DeterministicAcrossJobs(t *testing.T) {
	e := newEnv(t)
	db := e.manyTables(t, 6)
	run := func(jobs int) map[string]string {
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		if err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: dir, Writer: writer.NewD1(datafile.Options{})}); err != nil {
			t.Fatalf("Run(jobs=%d): %v", jobs, err)
		}
		return readFiles(t, dir)
	}
	want := run(1)
	if got := run(1); !reflect.DeepEqual(got, want) {
		t.Errorf("two dumps of the same data differ")
	}
	if got := run(4); !reflect.DeepEqual(got, want) {
		t.Errorf("the output with 4 jobs differs from the serial output")
	}
}

// TestD1StaleFilesSwitchedTargets: switching between --target sqlite and
// --target d1 in one output directory deletes the files of the other target.
func TestD1StaleFilesSwitchedTargets(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY)", "INSERT INTO t VALUES (1)")
	dir := t.TempDir()

	e.dumpSQLite(t, dir, datafile.Options{}, db)
	if got := readFiles(t, dir); len(got) != 2 {
		t.Fatalf("sqlite output: got files %v, want schema and data", keys(got))
	}
	e.dumpD1(t, dir, datafile.Options{}, db)
	if got := readFiles(t, dir); len(got) != 1 || got[naming.D1File(db)] == "" {
		t.Fatalf("after switching to d1: got files %v, want only %s", keys(got), naming.D1File(db))
	}
	e.dumpSQLite(t, dir, datafile.Options{}, db)
	got := readFiles(t, dir)
	if _, ok := got[naming.D1File(db)]; ok {
		t.Errorf("the d1 file remains after switching back to sqlite: %v", keys(got))
	}
	if len(got) != 2 {
		t.Errorf("after switching back to sqlite: got files %v, want schema and data", keys(got))
	}
}

// TestD1RowsTooLargeAndKeepsPreviousDump: a row that cannot fit in one D1
// INSERT statement stops the run with the table, the row key and the limit (no
// value), and leaves the previous dump as it was without temporary files.
func TestD1RowsTooLargeAndKeepsPreviousDump(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE big (id INT PRIMARY KEY, b LONGBLOB)",
		"INSERT INTO big VALUES (1, X'AB')")
	dir := t.TempDir()
	e.dumpD1(t, dir, datafile.Options{}, db)
	before := readFiles(t, dir)

	e.exec(t, "INSERT INTO big VALUES (2, X'"+strings.Repeat("AB", 60000)+"')")
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Writer: writer.NewD1(datafile.Options{})})
	if err == nil {
		t.Fatal("a row over the D1 limit was accepted")
	}
	for _, want := range []string{`table "` + db + `.big"`, "row key (id=2)", "100000"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "ABAB") {
		t.Errorf("error shows the value: %q", err)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("previous dump changed after a failed run:\nbefore %v\nafter  %v", keys(before), keys(after))
	}
}

// d1Schema builds a small schema of the named tables (in the order given) for
// the D1 staging tests that need no MySQL server.
func d1Schema(names ...string) writer.Schema {
	sc := writer.Schema{DB: "d", Defs: map[string]source.TableDef{}}
	for _, name := range names {
		sc.Tables = append(sc.Tables, source.TableInfo{
			Name: name,
			Columns: []sqlvalue.Column{
				{Name: "id", TypeName: "INT"},
				{Name: "s", TypeName: "VARCHAR"},
			},
			OrderBy: []string{"id"},
		})
		sc.Defs[name] = source.TableDef{Columns: []source.ColumnDef{
			{Name: "id", Type: "int", DataType: "int"},
			{Name: "s", Type: "varchar(20)", DataType: "varchar", Nullable: true},
		}}
	}
	return sc
}

// TestD1SingleFileStagingJoinsTables: writeSingleFile stages the schema and
// the table parts, joins them in table order into one staged file, and leaves
// nothing but that file after the commit.
func TestD1SingleFileStagingJoinsTables(t *testing.T) {
	dir := t.TempDir()
	opt := Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewD1(datafile.Options{RowsPerInsert: 2})}
	sc := d1Schema("a", "b")
	plan := naming.NewPlan("d", []string{"a", "b"})
	st := &stage{dir: dir}
	var tot dbTotals
	if err := writeSingleFile(context.Background(), opt, []rowSource{fakeRows{n: 3}}, "d", sc, plan, map[string]string{}, st, &tot, ".d1.sql"); err != nil {
		t.Fatal(err)
	}
	if tot.tables != 2 || tot.rows != 6 || tot.files != 1 {
		t.Errorf("totals = %+v, want 2 tables, 6 rows, 1 file", tot)
	}
	if len(st.files) != 1 || len(st.rawTemps) != 0 {
		t.Errorf("staged files = %d, raw temps = %d, want 1 and 0", len(st.files), len(st.rawTemps))
	}
	// Nothing at the final path before the commit.
	if _, err := os.Stat(filepath.Join(dir, "d.d1.sql")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the final file exists before the commit: %v", err)
	}
	if err := st.commit(); err != nil {
		t.Fatal(err)
	}
	files := readFiles(t, dir)
	text, ok := files["d.d1.sql"]
	if !ok || len(files) != 1 {
		t.Fatalf("files after commit = %v, want only d.d1.sql", keys(files))
	}
	if !strings.HasPrefix(text, "PRAGMA defer_foreign_keys=on;\n") {
		t.Errorf("the file does not start with the PRAGMA: %.60q", text)
	}
	ai, bi := strings.Index(text, "INSERT INTO `a`"), strings.Index(text, "INSERT INTO `b`")
	if ai < 0 || bi < 0 || ai > bi {
		t.Errorf("INSERTs are not in table order (a at %d, b at %d)", ai, bi)
	}
	if strings.Contains(text, "BEGIN;") || strings.Contains(text, "COMMIT;") {
		t.Errorf("the file has a transaction:\n%s", text)
	}
	if n := strings.Count(text, "row 0"); n != 2 {
		t.Errorf("row 0 appears %d times, want once per table", n)
	}
}

// TestD1LargeFileWarning: a D1 file over 5 GiB logs a warning (not an error); a
// file at the limit does not.
func TestD1LargeFileWarning(t *testing.T) {
	var quiet bytes.Buffer
	warnD1FileSize(testLogger(&quiet), "d", filepath.Join("out", "d.d1.sql"), d1MaxFileBytes)
	if quiet.Len() != 0 {
		t.Errorf("a file at the limit warned:\n%s", quiet.String())
	}
	var log bytes.Buffer
	warnD1FileSize(testLogger(&log), "d", filepath.Join("out", "d.d1.sql"), d1MaxFileBytes+1)
	text := log.String()
	if !strings.Contains(text, "level=WARN") || !strings.Contains(text, "5 GiB") ||
		!strings.Contains(text, "database=d") || !strings.Contains(text, "file=d.d1.sql") {
		t.Errorf("warning = %q", text)
	}
}

// TestD1SingleFileStagingGzip: with --compress gzip the table parts are raw
// and the one .d1.sql.gz holds a single gzip stream of the same contents.
func TestD1SingleFileStagingGzip(t *testing.T) {
	run := func(gz bool) string {
		dir := t.TempDir()
		opt := Options{OutDir: dir, Log: testLogger(io.Discard), Gzip: gz, Writer: writer.NewD1(datafile.Options{RowsPerInsert: 2})}
		plan := naming.NewPlanWith("d", []string{"a", "b"}, naming.PlanOptions{Gzip: gz})
		st := &stage{dir: dir, gzip: gz}
		var tot dbTotals
		if err := writeSingleFile(context.Background(), opt, []rowSource{fakeRows{n: 3}}, "d", d1Schema("a", "b"), plan, map[string]string{}, st, &tot, ".d1.sql"); err != nil {
			t.Fatal(err)
		}
		if err := st.commit(); err != nil {
			t.Fatal(err)
		}
		files := readFiles(t, dir)
		name := plan.SingleFile(".d1.sql")
		text, ok := files[name]
		if !ok || len(files) != 1 {
			t.Fatalf("gzip=%v: files = %v, want only %s", gz, keys(files), name)
		}
		if !gz {
			return text
		}
		zr, err := gzip.NewReader(strings.NewReader(text))
		if err != nil {
			t.Fatalf("not a gzip stream: %v", err)
		}
		defer func() { _ = zr.Close() }()
		plain, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("reading gzip: %v", err)
		}
		return string(plain)
	}
	if plain, packed := run(false), run(true); plain != packed {
		t.Errorf("the decompressed gzip output differs from the plain output:\nplain  %.200q\npacked %.200q", plain, packed)
	}
}

// TestD1SingleFileStagingFailureCleansUp: a read failure or a write failure
// during the join leaves no file behind.
func TestD1SingleFileStagingFailureCleansUp(t *testing.T) {
	boom := errors.New("connection lost")
	dir := t.TempDir()
	opt := Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewD1(datafile.Options{})}
	st := &stage{dir: dir}
	var tot dbTotals
	err := writeSingleFile(context.Background(), opt, []rowSource{fakeRows{n: 10, failAt: 5, err: boom}}, "d", d1Schema("a"), naming.NewPlan("d", []string{"a"}), map[string]string{}, st, &tot, ".d1.sql")
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the read error", err)
	}
	if err := st.discard(); err != nil {
		t.Fatal(err)
	}
	if left := dirEntries(t, dir); len(left) != 0 {
		t.Errorf("left behind after a read failure: %v", left)
	}

	// A write failure while the parts are appended: the first Write is the
	// schema, the second is the data of the table.
	dir = t.TempDir()
	opt = Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewD1(datafile.Options{}),
		FileWriter: func(path string, f *os.File) io.Writer {
			return &failSecondWrite{f: f}
		}}
	st = &stage{dir: dir, wrap: opt.FileWriter}
	err = writeSingleFile(context.Background(), opt, []rowSource{fakeRows{n: 3}}, "d", d1Schema("a"), naming.NewPlan("d", []string{"a"}), map[string]string{}, st, &tot, ".d1.sql")
	if err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("err = %v, want the injected append failure", err)
	}
	if err := st.discard(); err != nil {
		t.Fatal(err)
	}
	if left := dirEntries(t, dir); len(left) != 0 {
		t.Errorf("left behind after a write failure: %v", left)
	}
}

type failSecondWrite struct {
	f      *os.File
	writes int
}

func (w *failSecondWrite) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 2 {
		return 0, errors.New("injected failure")
	}
	return w.f.Write(p)
}

// TestD1WriteFailureKeepsPreviousDump: a write failure while staging the one
// file leaves the earlier dump alone and removes the temporary files.
func TestD1WriteFailureKeepsPreviousDump(t *testing.T) {
	e := newEnv(t)
	db := e.threeTables(t)
	dir := t.TempDir()
	e.dumpD1(t, dir, datafile.Options{}, db)
	before := readFiles(t, dir)

	e.exec(t, "INSERT INTO a VALUES (10)")
	fail := failOn(filepath.Join(dir, naming.D1File(db)))
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
		Writer: writer.NewD1(datafile.Options{}), FileWriter: fail})
	if err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("Run = %v, want the injected write failure", err)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("previous dump changed after a failed run:\nbefore %v\nafter  %v", keys(before), keys(after))
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".mysqldance-") && ent.Name() != lockFileName {
				t.Errorf("temporary file left after a failed run: %s", ent.Name())
			}
		}
	}
}
