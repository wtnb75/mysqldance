package dump

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// noRead is a row source that must never be asked for rows.
type noRead struct{ t *testing.T }

func (n noRead) EachRow(context.Context, source.TableInfo, func([]sqlvalue.Value) error) error {
	n.t.Error("EachRow was called for a table dumped without data")
	return nil
}

// writeOne runs writeTable for streamTable (with NoData set as given) and
// returns the content of its data file and the log.
func writeOne(t *testing.T, rows rowSource, noData bool) (string, string) {
	t.Helper()
	dir := t.TempDir()
	var log bytes.Buffer
	opt := Options{OutDir: dir, Log: testLogger(&log), Writer: writer.NewMySQL(datafile.Options{})}
	st := &stage{dir: dir}
	info := streamTable
	info.NoData = noData
	res, err := writeTable(context.Background(), opt, rows, naming.NewPlan("d", []string{"t"}), "d", info, st)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.commit(); err != nil {
		t.Fatal(err)
	}
	if len(res.names) != 1 {
		t.Fatalf("data files = %v, want one", res.names)
	}
	b, err := os.ReadFile(filepath.Join(dir, res.names[0]))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), log.String()
}

func (e *env) dumpNoData(t *testing.T, dir, db string, noData ...string) (string, error) {
	t.Helper()
	var log bytes.Buffer
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), NoDataTables: noData})
	return log.String(), err
}

func TestNoDataTable(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE keep (id INT PRIMARY KEY)",
		"CREATE TABLE cache (id INT PRIMARY KEY)",
		"INSERT INTO keep VALUES (1)", "INSERT INTO cache VALUES (1), (2)",
		"CREATE TRIGGER cache_bi BEFORE INSERT ON cache FOR EACH ROW SET @x = 1",
	)
	dir := t.TempDir()
	// The data of an earlier dump that included the table.
	e.dump(t, dir, db)
	if !strings.Contains(readFiles(t, dir)[naming.DataFile(db, "cache")], "INSERT") {
		t.Fatal("the full dump has no rows of cache")
	}

	log, err := e.dumpNoData(t, dir, db, db+".cache")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	files := readFiles(t, dir)
	if !strings.Contains(files[naming.SchemaFile(db)], "CREATE TABLE `cache`") {
		t.Errorf("the schema file lacks cache:\n%s", files[naming.SchemaFile(db)])
	}
	if !strings.Contains(files[naming.TriggersFile(db)], "cache_bi") {
		t.Errorf("the trigger of cache is gone")
	}
	data, ok := files[naming.DataFile(db, "cache")]
	if !ok {
		t.Fatalf("the data file of cache is missing: %v", files)
	}
	if strings.Contains(data, "INSERT") {
		t.Errorf("the data file of cache has rows:\n%s", data)
	}
	if !strings.Contains(files[naming.DataFile(db, "keep")], "INSERT") {
		t.Errorf("the rows of keep are gone")
	}
	if !strings.Contains(log, "data=skipped") || strings.Count(log, "data=skipped") != 1 {
		t.Errorf("the log should say data=skipped once:\n%s", log)
	}

	// Without the option the output is as it was.
	again := t.TempDir()
	if _, err := e.dumpNoData(t, again, db); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readFiles(t, again)[naming.DataFile(db, "cache")], "INSERT") == false {
		t.Error("a dump without the option lost the rows of cache")
	}
}

func TestNoDataTableBadSpecsTouchNothing(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY)", "CREATE VIEW v AS SELECT id FROM t")
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  "+db+".t.id:\n    use: keep\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	for name, opt := range map[string]Options{
		"missing table":  {NoDataTables: []string{db + ".nope"}},
		"view":           {NoDataTables: []string{db + ".v"}},
		"other database": {NoDataTables: []string{"other_db.t"}},
		"both lists":     {NoDataTables: []string{db + ".t"}, ExcludeTables: []string{db + ".t"}},
		"mask rule":      {NoDataTables: []string{db + ".t"}, Mask: rules},
	} {
		dir := filepath.Join(t.TempDir(), "out")
		opt.Source, opt.DBs, opt.OutDir = e.cfg, []string{db}, dir
		opt.MaskSalt = &salt
		if err := Run(context.Background(), opt); err == nil {
			t.Errorf("%s: Run succeeded", name)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the output directory was created (stat err = %v)", name, err)
		}
	}
}

func TestWriteTableNoDataReadsNothingAndWritesTheEmptyFile(t *testing.T) {
	got, log := writeOne(t, noRead{t}, true)
	want, wantLog := writeOne(t, fakeRows{n: 0}, false)
	if got != want {
		t.Errorf("data file of a table without data differs from that of an empty table:\n%q\nvs\n%q", got, want)
	}
	if !strings.Contains(log, "table dumped") || !strings.Contains(log, "data=skipped") || !strings.Contains(log, "rows=0") {
		t.Errorf("log lacks the table dumped line with data=skipped and rows=0:\n%s", log)
	}
	if strings.Contains(wantLog, "data=") {
		t.Errorf("the log of a table that was read mentions data=:\n%s", wantLog)
	}
}
