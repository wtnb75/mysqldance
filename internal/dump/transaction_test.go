package dump

import (
	"context"
	"io"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/sqlvalue"
)

// The data files of --target mysql are one transaction each (B-243): the output
// restores, is the same on every run and with any --jobs, and without the two
// lines it is what --no-transaction writes.
func TestMySQLDataFilesAreTransactions(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE many (id INT PRIMARY KEY, v VARCHAR(20))",
		"CREATE TABLE no_rows (id INT PRIMARY KEY)",
		"CREATE TABLE other (id INT PRIMARY KEY)",
	)
	values := make([]string, 500)
	for i := range values {
		values[i] = "(" + strconv.Itoa(i) + ",'v" + strconv.Itoa(i) + "')"
	}
	e.exec(t, "INSERT INTO many VALUES "+strings.Join(values, ","), "INSERT INTO other VALUES (1),(2)")
	want := e.contents(t, db)

	run := func(jobs int, noTransaction bool) map[string]string {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard),
			NoTransaction: noTransaction, Data: datafile.Options{RowsPerFile: 100, RowsPerInsert: 20}})
		if err != nil {
			t.Fatalf("Run(jobs %d): %v", jobs, err)
		}
		if !noTransaction && jobs == 1 {
			e.exec(t, "DROP DATABASE "+sqlvalue.QuoteIdent(db))
			e.restore(t, dir)
			if got := e.contents(t, db); !reflect.DeepEqual(got, want) {
				t.Errorf("restored rows differ:\n got: %v\nwant: %v", got, want)
			}
		}
		return readFiles(t, dir)
	}

	wrapped := run(1, false)
	if again := run(1, false); !maps.Equal(wrapped, again) {
		t.Error("two runs differ")
	}
	if !e.isTiDB(t) {
		if jobs := run(3, false); !maps.Equal(wrapped, jobs) {
			t.Error("--jobs 3 differs from --jobs 1")
		}
	}
	plain := run(1, true)
	split := 0
	for name, text := range wrapped {
		stripped := text
		if strings.Contains(name, ".10-data.") && strings.Contains(text, "\nINSERT INTO ") {
			if strings.Contains(name, ".10-data.many.") {
				split++
			}
			if strings.Count(text, "\nSTART TRANSACTION;\nINSERT INTO ") != 1 || !strings.HasSuffix(text, ";\nCOMMIT;\n") {
				t.Errorf("%s is not one transaction", name)
			}
			stripped = strings.TrimSuffix(strings.Replace(text, "START TRANSACTION;\n", "", 1), "COMMIT;\n")
		} else if strings.Contains(text, "START TRANSACTION") || strings.Contains(text, "COMMIT;") {
			t.Errorf("%s has no INSERT but has a transaction", name)
		}
		if stripped != plain[name] {
			t.Errorf("%s: --no-transaction differs in more than the two lines", name)
		}
	}
	if split < 2 || len(plain) != len(wrapped) {
		t.Errorf("%d files of the split table, %d and %d files", split, len(wrapped), len(plain))
	}
}
