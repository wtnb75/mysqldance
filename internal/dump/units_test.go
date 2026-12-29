package dump

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/naming"
)

func touchFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func unitKeys(units []fileUnit) []string {
	var keys []string
	for _, u := range units {
		keys = append(keys, string(u.Kind)+"/"+u.Table)
	}
	return keys
}

func TestOwnedUnitsGroupsFilesIntoUnits(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"orders", "users"})
	touchFiles(t, dir,
		"shop.90-constraints.sql",
		"shop.20-triggers.sql",
		"shop.25-events.sql",
		"shop.17-views.sql",
		"shop.15-routines.sql",
		"shop.10-data.users.sql",
		"shop.10-data.orders.0002.sql",
		"shop.10-data.orders.0001.sql",
		"shop.10-data.orders.0003.sql",
		"shop.00-schema.sql",
	)
	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"schema/", "data/orders", "data/users", "routines/", "views/", "triggers/", "events/", "constraints/"}
	if got := unitKeys(units); !reflect.DeepEqual(got, wantKeys) {
		t.Fatalf("units = %v, want %v", got, wantKeys)
	}
	wantOrders := []string{"shop.10-data.orders.0001.sql", "shop.10-data.orders.0002.sql", "shop.10-data.orders.0003.sql"}
	if !reflect.DeepEqual(units[1].Files, wantOrders) {
		t.Errorf("orders files = %v, want %v in part order", units[1].Files, wantOrders)
	}
	if !reflect.DeepEqual(units[2].Files, []string{"shop.10-data.users.sql"}) {
		t.Errorf("users files = %v", units[2].Files)
	}
}

// A table written as one file in one run and as several in another keeps its
// unit: the files of both runs belong to the same table.
func TestOwnedUnitsKeepsATableTogetherWhenItsPartCountChanges(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"orders"})
	touchFiles(t, dir, "shop.10-data.orders.sql", "shop.10-data.orders.0002.sql", "shop.10-data.orders.0001.sql")
	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 1 || units[0].Table != "orders" {
		t.Fatalf("units = %v, want one data unit of orders", unitKeys(units))
	}
	want := []string{"shop.10-data.orders.sql", "shop.10-data.orders.0001.sql", "shop.10-data.orders.0002.sql"}
	if !reflect.DeepEqual(units[0].Files, want) {
		t.Errorf("files = %v, want %v", units[0].Files, want)
	}
}

// The units are in the order of the file names, not of the table names: '-'
// sorts before '.', so the file of "t-x" comes before that of "t".
func TestOwnedUnitsAreInFileNameOrder(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"t", "t-x"})
	touchFiles(t, dir, "shop.10-data.t.sql", "shop.10-data.t-x.sql")
	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := unitKeys(units), []string{"data/t-x", "data/t"}; !reflect.DeepEqual(got, want) {
		t.Errorf("units = %v, want %v", got, want)
	}
}

// The shortened and the unshortened spelling of a name are one unit (B-297):
// --summary groups the database and table parts by the hash of the escaped
// name. All the files of both spellings stay in the unit.
func TestOwnedUnitsMergesShortenedAndUnshortenedSpellings(t *testing.T) {
	assertOneUnit := func(t *testing.T, units []fileUnit, want []string) {
		t.Helper()
		var got []string
		for _, u := range units {
			got = append(got, u.Files...)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("unit files = %v, want %v", got, want)
		}
	}
	t.Run("database part", func(t *testing.T) {
		dir := t.TempDir()
		db, table := strings.Repeat("d", 120), strings.Repeat("t", 120)
		plain := naming.NewPlan(db, []string{table})
		gz := naming.NewPlanWith(db, []string{table}, naming.PlanOptions{Gzip: true})
		if plain.DBShortened() || !gz.DBShortened() {
			t.Fatal("the test needs the database part to be shortened by .gz only")
		}
		files := []string{plain.SchemaFile(), gz.SchemaFile(), plain.DataFile(table), gz.DataFile(table)}
		touchFiles(t, dir, files...)
		units, err := ownedUnits(dir, plain)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := unitKeys(units), []string{"schema/", "data/" + table}; !reflect.DeepEqual(got, want) {
			t.Fatalf("units = %v, want %v", got, want)
		}
		assertOneUnit(t, units, files)
	})
	t.Run("table part", func(t *testing.T) {
		dir := t.TempDir()
		db, table := "shop", strings.Repeat("t", 238)
		plain := naming.NewPlan(db, []string{table})
		gz := naming.NewPlanWith(db, []string{table}, naming.PlanOptions{Gzip: true})
		if plain.TableShortened(table, 1) || !gz.TableShortened(table, 1) {
			t.Fatal("the test needs the table part to be shortened by .gz only")
		}
		files := []string{plain.DataFile(table), gz.DataFile(table)}
		touchFiles(t, dir, files...)
		units, err := ownedUnits(dir, plain)
		if err != nil {
			t.Fatal(err)
		}
		if len(units) != 1 {
			t.Fatalf("units = %v, want one data unit", unitKeys(units))
		}
		assertOneUnit(t, units, files)
	})
}

// Files that spell the database part with the case-safe escape and with the
// plain escape are not one stream: the two spellings of a name have different
// hashes, so a unit holds the files of one spelling (B-130, B-297).
func TestOwnedUnitsKeepsSpellingsOfTheDatabasePartApart(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("Shop", nil)
	plain, caseSafe := naming.EscapeName("Shop"), naming.EscapeNameCaseSafe("Shop")
	touchFiles(t, dir, plain+".00-schema.sql", caseSafe+".00-schema.sql", plain+".10-data.t.sql", caseSafe+".10-data.t.sql")
	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 4 {
		t.Fatalf("units = %v, want 4 (two schema, two data)", unitKeys(units))
	}
	for _, u := range units {
		if len(u.Files) != 1 {
			t.Errorf("unit %s/%s has files %v, want one", u.Kind, u.Table, u.Files)
		}
	}
}

func TestOwnedUnitsIgnoresFilesTheDumpDoesNotOwn(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"orders"})
	touchFiles(t, dir,
		"shop.00-schema.sql",
		"other.00-schema.sql",
		"other.10-data.t.sql",
		"shopx.10-data.t.sql",
		"README.md",
		".mysqldance-0001.tmp",
	)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := unitKeys(units), []string{"schema/"}; !reflect.DeepEqual(got, want) {
		t.Errorf("units = %v, want %v", got, want)
	}
}

// An owned name that ParseFile cannot take apart still belongs to the dump
// (removeStale deletes it), so it must not vanish from the units.
func TestOwnedUnitsKeepsOwnedFilesWithUnparsableNames(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"orders"})
	odd := "shop.10-data.a.b.c.sql"
	touchFiles(t, dir, odd, "shop.00-schema.sql")
	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, u := range units {
		files = append(files, u.Files...)
	}
	slices.Sort(files)
	if want := []string{"shop.00-schema.sql", odd}; !reflect.DeepEqual(files, want) {
		t.Errorf("files = %v, want %v", files, want)
	}
}

func TestOwnedUnitsRefusesAnOwnedEntryThatIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", nil)
	if err := os.Mkdir(filepath.Join(dir, "shop.00-schema.sql"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ownedUnits(dir, plan); err == nil {
		t.Fatal("want an error for a directory with an owned name")
	}
}

func TestOwnedUnitsOfAMissingDirectoryFails(t *testing.T) {
	if _, err := ownedUnits(filepath.Join(t.TempDir(), "nope"), naming.NewPlan("shop", nil)); err == nil {
		t.Fatal("want an error for a missing directory")
	}
}

// The files of the units are exactly the files removeStale looks at: those
// not written again are removed, the others and the foreign files stay. So the
// files a summary reports on are the files the commit changes.
func TestOwnedUnitsFilesAreTheFilesRemoveStaleChanges(t *testing.T) {
	dir := t.TempDir()
	// A mix of forms of the database part: plain, shortened, case-safe.
	db := "Shop" + strings.Repeat("d", 200)
	plan := naming.NewPlan(db, []string{"orders", "users"})
	owned := []string{
		plan.SchemaFile(), plan.RoutinesFile(), plan.ViewsFile(), plan.TriggersFile(), plan.EventsFile(), plan.ConstraintsFile(),
		plan.DataFile("users"),
	}
	owned = append(owned, plan.DataFileParts("orders", 3)...)
	owned = append(owned, naming.EscapeNameCaseSafe(db)+".10-data.old.sql", naming.EscapeName(db)+".10-data.a.b.c.sql")
	foreign := []string{"other.00-schema.sql", "README.md", ".mysqldance-0007.tmp", "notes.sql"}
	touchFiles(t, dir, owned...)
	touchFiles(t, dir, foreign...)

	units, err := ownedUnits(dir, plan)
	if err != nil {
		t.Fatal(err)
	}
	var unitFiles []string
	for _, u := range units {
		unitFiles = append(unitFiles, u.Files...)
	}
	slices.Sort(unitFiles)
	wantOwned := slices.Clone(owned)
	slices.Sort(wantOwned)
	if !reflect.DeepEqual(unitFiles, wantOwned) {
		t.Fatalf("unit files = %v\nwant owned files = %v", unitFiles, wantOwned)
	}

	written := map[string]bool{plan.SchemaFile(): true, plan.DataFile("users"): true}
	if err := removeStale(testLogger(io.Discard), dir, db, plan, written); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	var wantLeft []string
	for _, f := range unitFiles {
		if written[f] {
			wantLeft = append(wantLeft, f)
		}
	}
	wantLeft = append(wantLeft, foreign...)
	slices.Sort(wantLeft)
	if !reflect.DeepEqual(left, wantLeft) {
		t.Errorf("after removeStale: %v, want %v (the unit files minus the written ones are removed)", left, wantLeft)
	}
}
