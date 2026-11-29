package source

import (
	"context"
	"strings"
	"testing"
)

// A spec of a database that is not dumped, a spec of the wrong form and a table
// named by both lists fail before any connection is made.
func TestOpenRejectsBadNoDataSpecs(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		want []string
	}{
		{"other database", Config{NoDataTables: []string{"other.t"}}, []string{`"other.t"`, "no-data table"}},
		{"no dot", Config{NoDataTables: []string{"nodot"}}, []string{`"nodot"`, "no-data table"}},
		{"both lists", Config{ExcludeTables: []string{"db1.t"}, NoDataTables: []string{"db1.t"}}, []string{`"db1.t"`, "exclude table", "no-data table"}},
	} {
		_, err := Open(context.Background(), tt.cfg, "db1")
		if err == nil {
			t.Errorf("%s: Open succeeded", tt.name)
			continue
		}
		for _, w := range tt.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: err = %v, want it to contain %s", tt.name, err, w)
			}
		}
	}
}

// With several tables in both lists the error names the first in sorted order,
// not whichever a map iteration meets first.
func TestCheckNoOverlapResolvedNamesTheFirstSorted(t *testing.T) {
	exclude := excludeSet{"db2": {"b": true}, "db1": {"z": true, "a": true, "m": true}}
	noData := excludeSet{"db2": {"b": true}, "db1": {"m": true, "a": true, "z": true}}
	for range 50 {
		err := checkNoOverlapResolved(exclude, noData)
		if err == nil || !strings.Contains(err.Error(), `"db1.a"`) {
			t.Fatalf("err = %v, want it to name db1.a", err)
		}
	}
}

func TestNoDataTableIsMarkedAndKeptInTheListings(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE keep (id INT PRIMARY KEY)",
		"CREATE TABLE cache (id INT PRIMARY KEY, v INT)",
		"CREATE VIEW v AS SELECT id FROM keep",
	)
	cfg.NoDataTables = []string{db + ".cache"}
	s := openSnapshot(t, cfg, db)
	ctx := context.Background()

	tables, _, err := s.Tables(ctx)
	if err != nil {
		t.Fatalf("Tables: %v", err)
	}
	got := map[string]bool{}
	for _, ti := range tables {
		got[ti.Name] = ti.NoData
		if ti.Name == "cache" && !strings.Contains(ti.Create, "CREATE TABLE") {
			t.Errorf("the definition of cache is missing: %q", ti.Create)
		}
	}
	if len(got) != 2 || got["keep"] || !got["cache"] {
		t.Errorf("NoData by table = %v, want only cache marked", got)
	}

	objects, err := s.Objects(ctx)
	if err != nil {
		t.Fatalf("Objects: %v", err)
	}
	for _, o := range objects {
		if o.NoData != (o.Name == "cache") {
			t.Errorf("Object %s: NoData = %v", o.Name, o.NoData)
		}
		if o.Excluded {
			t.Errorf("Object %s: Excluded is set", o.Name)
		}
	}
}

func TestNoDataTableMustBeABaseTableOfADumpedDatabase(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE t (id INT PRIMARY KEY)", "CREATE VIEW v AS SELECT id FROM t")
	for _, spec := range []string{db + ".nope", db + ".v"} {
		cfg.NoDataTables = []string{spec}
		_, err := Open(context.Background(), cfg, db)
		if err == nil || !strings.Contains(err.Error(), spec) || !strings.Contains(err.Error(), "no-data table") {
			t.Errorf("no-data table %q: err = %v, want an error naming it", spec, err)
		}
	}
}
