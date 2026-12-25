package dump

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Tests of Options.Summary in Run (B-131). They need a MySQL server.

func (e *env) runSummary(t *testing.T, dir string, jobs int, db string) (Summary, bool, error) {
	t.Helper()
	cfg := e.cfg
	cfg.Jobs = jobs
	var got Summary
	called := false
	err := Run(context.Background(), Options{
		Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&strings.Builder{}),
		Summary: func(s Summary) { got, called = s, true },
	})
	return got, called, err
}

func TestRunSummaryOfFirstAndLaterRuns(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE a (id INT PRIMARY KEY)", "CREATE TABLE b (id INT PRIMARY KEY)",
		"INSERT INTO a VALUES (1),(2),(3)", "INSERT INTO b VALUES (1)",
	)
	dir := filepath.Join(t.TempDir(), "out") // does not exist yet

	first, called, err := e.runSummary(t, dir, 1, db)
	if err != nil || !called {
		t.Fatalf("first run: called=%v err=%v", called, err)
	}
	if len(first.Units) == 0 {
		t.Fatal("first run: no units")
	}
	for _, u := range first.Units {
		if u.Status != StatusAdded {
			t.Errorf("first run: %s/%s is %s, want added", u.Kind, u.Table, u.Status)
		}
	}

	e.exec(t, "INSERT INTO a VALUES (4)", "DELETE FROM b")
	second, _, err := e.runSummary(t, dir, 1, db)
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]UnitStatus{}
	counts := map[string][2]int64{}
	for _, u := range second.Units {
		key := string(u.Kind) + "/" + u.Table
		status[key] = u.Status
		counts[key] = [2]int64{u.Added, u.Removed}
	}
	if status["data/a"] != StatusChanged || counts["data/a"] != [2]int64{1, 0} {
		t.Errorf("a: %s %v, want changed +1 -0", status["data/a"], counts["data/a"])
	}
	if status["data/b"] != StatusChanged || counts["data/b"] != [2]int64{0, 1} {
		t.Errorf("b: %s %v, want changed +0 -1", status["data/b"], counts["data/b"])
	}
	if status["schema/"] != StatusUnchanged {
		t.Errorf("schema: %s, want unchanged", status["schema/"])
	}

	// The order does not depend on --jobs.
	again, _, err := e.runSummary(t, dir, 4, db)
	if err != nil {
		t.Fatal(err)
	}
	third, _, err := e.runSummary(t, dir, 1, db)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, third) {
		t.Errorf("summary depends on --jobs:\n%+v\n%+v", again, third)
	}
}

// Gzip with Summary gives the same per-unit counts as without compression, and
// Summary does not change the output files (B-263).
func TestRunSummaryWithGzip(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE a (id INT PRIMARY KEY)", "CREATE TABLE b (id INT PRIMARY KEY)",
		"INSERT INTO a VALUES (1),(2)", "INSERT INTO b VALUES (1)",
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
	plainDir := filepath.Join(t.TempDir(), "plain")
	plainNoSummary := filepath.Join(t.TempDir(), "plain-nosummary")
	gzDir := filepath.Join(t.TempDir(), "gz")
	gzNoSummary := filepath.Join(t.TempDir(), "gz-nosummary")
	run(plainNoSummary, false, false)
	run(plainDir, false, true)
	run(gzNoSummary, true, false)
	run(gzDir, true, true)

	e.exec(t, "INSERT INTO a VALUES (3),(4)", "DELETE FROM b")
	plainSum := run(plainDir, false, true)
	gzSum := run(gzDir, true, true)
	if !reflect.DeepEqual(plainSum, gzSum) {
		t.Errorf("gzip summary differs from uncompressed:\ngzip  %+v\nplain %+v", gzSum, plainSum)
	}
	run(plainNoSummary, false, false)
	run(gzNoSummary, true, false)
	if plain, noSummary := readFiles(t, plainDir), readFiles(t, plainNoSummary); !reflect.DeepEqual(plain, noSummary) {
		t.Error("the files of a plain run differ with and without --summary")
	}
	if gz, noSummary := readFiles(t, gzDir), readFiles(t, gzNoSummary); !reflect.DeepEqual(gz, noSummary) {
		t.Error("the files of a gzip run differ with and without --summary")
	}
}

// A comparison that fails is a failure before the commit: the earlier dump is
// as it was, no temporary file is left, and the callback is not called. Without
// Summary the same run does not open the earlier file and succeeds.
func TestRunSummaryFailureLeavesEarlierDump(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("file permissions do not stop root")
	}
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE a (id INT PRIMARY KEY)", "INSERT INTO a VALUES (1)")
	dir := filepath.Join(t.TempDir(), "out")
	if _, _, err := e.runSummary(t, dir, 1, db); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, db+".10-data.a.sql")
	// Write-only: the rename over it still works, but it cannot be read.
	if err := os.Chmod(data, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(data, 0o644) })
	listing := func() []string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, en := range entries {
			if en.Name() != lockFileName {
				names = append(names, en.Name())
			}
		}
		return names
	}
	before := listing()
	e.exec(t, "INSERT INTO a VALUES (2)")

	_, called, err := e.runSummary(t, dir, 1, db)
	if err == nil || called {
		t.Fatalf("err=%v called=%v, want an error and no call", err, called)
	}
	if after := listing(); !reflect.DeepEqual(before, after) {
		t.Errorf("directory after the failure: %v, want %v", after, before)
	}

	if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&strings.Builder{})}); err != nil {
		t.Errorf("run without Summary: %v", err)
	}
}
