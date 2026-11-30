package dump

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/writer"
)

// With --target sqlite or postgres, a value that kept its original bytes stops
// the run before the output directory changes, and names the table, the column
// and the row key; with --replace-unmappable the run goes on and logs one WARN
// per table and column with the count (B-235).
func TestPostgresSQLiteReplaceUnmappableOnAServer(t *testing.T) {
	targets := map[string]func(replace bool) writer.Writer{
		"sqlite":   func(r bool) writer.Writer { return writer.NewSQLite(datafile.Options{}).WithReplaceUnmappable(r) },
		"postgres": func(r bool) writer.Writer { return writer.NewPostgres(datafile.Options{}).WithReplaceUnmappable(r) },
	}
	for name, mk := range targets {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			db := uniqueName(t)
			e.createDB(t, db)
			e.exec(t,
				"CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET cp932)",
				"INSERT INTO t VALUES (1, 'a'), (2, _cp932 X'8540'), (3, _cp932 X'3F'), (4, _cp932 X'61854062')",
			)
			run := func(dir string, replace bool) (string, error) {
				var log bytes.Buffer
				err := Run(context.Background(), Options{
					Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Writer: mk(replace),
				})
				return log.String(), err
			}

			failDir := t.TempDir()
			_, err := run(failDir, false)
			if err == nil {
				t.Fatal("the run did not stop")
			}
			for _, want := range []string{fmt.Sprintf("table %q", db+".t"), `column "v"`, "row key (id=2)", "--replace-unmappable"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if strings.Contains(strings.ToUpper(err.Error()), "8540") {
				t.Errorf("error carries the bytes: %v", err)
			}
			// The lock file is the run's own; nothing else may be left.
			entries, _ := os.ReadDir(failDir)
			for _, en := range entries {
				if en.Name() != ".mysqldance.lock" {
					t.Errorf("the failed run left %s in the output directory", en.Name())
				}
			}

			okDir := t.TempDir()
			log, err := run(okDir, true)
			if err != nil {
				t.Fatal(err)
			}
			var warns int
			for line := range strings.SplitSeq(log, "\n") {
				if strings.HasPrefix(line, "level=WARN ") && strings.Contains(line, "column `v` has 2 values") {
					warns++
					if !strings.Contains(line, " table=t") || !strings.Contains(line, " database="+db) {
						t.Errorf("warning lacks table or database: %s", line)
					}
				}
			}
			if warns != 1 {
				t.Errorf("%d warnings about column v, want 1:\n%s", warns, log)
			}
		})
	}
}
