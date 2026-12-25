package naming

import (
	"slices"
	"strings"
	"testing"
)

// Names of a --compress gzip run (B-160).

func TestPlanGzipAddsExtensionToEveryFile(t *testing.T) {
	p := NewPlanWith("db", []string{"t"}, PlanOptions{Gzip: true})
	got := []string{p.SchemaFile(), p.DataFile("t"), p.RoutinesFile(), p.ViewsFile(), p.TriggersFile(), p.EventsFile(), p.ConstraintsFile(), p.D1File()}
	got = append(got, p.DataFileParts("t", 2)...)
	want := []string{
		"db.00-schema.sql.gz", "db.10-data.t.sql.gz", "db.15-routines.sql.gz", "db.17-views.sql.gz",
		"db.20-triggers.sql.gz", "db.25-events.sql.gz", "db.90-constraints.sql.gz", "db.d1.sql.gz",
		"db.10-data.t.0001.sql.gz", "db.10-data.t.0002.sql.gz",
	}
	if !slices.Equal(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
}

// The extension counts toward the file name limit: a name that just fits as
// .sql is shortened as .sql.gz, and stays as it was without gzip.
func TestPlanGzipKeepsNamesWithinTheLimit(t *testing.T) {
	table := strings.Repeat("a", MaxFileNameBytes-len("db.10-data..sql"))
	db := strings.Repeat("d", MaxFileNameBytes-len(".90-constraints.sql"))

	if got := NewPlan("db", []string{table}).DataFile(table); len(got) != MaxFileNameBytes || got != "db.10-data."+table+".sql" {
		t.Errorf("without gzip the name changed: %d bytes %q", len(got), got)
	}
	p := NewPlanWith("db", []string{table}, PlanOptions{Gzip: true})
	if got := p.DataFile(table); len(got) > MaxFileNameBytes || !strings.HasSuffix(got, ".sql.gz") {
		t.Errorf("data file name is %d bytes: %q", len(got), got)
	}
	for _, n := range p.DataFileParts(table, 3) {
		if len(n) > MaxFileNameBytes {
			t.Errorf("part name is %d bytes: %q", len(n), n)
		}
	}
	if NewPlan(db, nil).DBShortened() {
		t.Error("without gzip the database part is shortened")
	}
	long := NewPlanWith(db, nil, PlanOptions{Gzip: true})
	if got := long.ConstraintsFile(); len(got) > MaxFileNameBytes {
		t.Errorf("constraints file name is %d bytes", len(got))
	}
}

// Files of both forms are owned whatever the run writes, so switching
// --compress leaves no file of the other form behind.
func TestIsOwnedCoversGzipNames(t *testing.T) {
	for _, p := range []*Plan{NewPlan("db", nil), NewPlanWith("db", nil, PlanOptions{Gzip: true})} {
		for _, name := range []string{
			"db.00-schema.sql", "db.00-schema.sql.gz", "db.10-data.t.sql.gz", "db.10-data.t.0001.sql.gz",
			"db.15-routines.sql.gz", "db.17-views.sql.gz", "db.20-triggers.sql.gz", "db.25-events.sql.gz",
			"db.90-constraints.sql.gz", "db.d1.sql", "db.d1.sql.gz",
		} {
			if !p.IsOwned(name) {
				t.Errorf("IsOwned(%q) = false", name)
			}
		}
		for _, name := range []string{
			"db.00-schema.gz", "db.00-schema.sql.bz2", "db.00-schema.sql.gz.bak", "db.00-schema.sql.gz.gz",
			"db.10-data.t.gz", "db2.00-schema.sql.gz", "db2.10-data.t.sql.gz",
		} {
			if p.IsOwned(name) {
				t.Errorf("IsOwned(%q) = true", name)
			}
		}
	}
	if !IsOwnedBy("db.10-data.t.sql.gz", "db") {
		t.Error("IsOwnedBy does not own a .sql.gz data file")
	}
}

// The README gives this as the size from which the database part of a name can
// differ between a plain and a gzip run.
func TestPlanGzipCanShortenADatabasePartOf120Bytes(t *testing.T) {
	db, table := strings.Repeat("d", 120), strings.Repeat("t", 120)
	if NewPlan(db, []string{table}).DBShortened() {
		t.Error("without gzip the database part is shortened")
	}
	if !NewPlanWith(db, []string{table}, PlanOptions{Gzip: true}).DBShortened() {
		t.Error("with gzip the database part is not shortened")
	}
}
