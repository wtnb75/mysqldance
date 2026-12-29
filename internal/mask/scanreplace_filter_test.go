//go:build betterleaks_default

package mask

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// filterCatalog has two tables with the same string column, so that the same
// scan_replace rule can be applied to two tables as a dump reads them in
// parallel.
func filterCatalog() Catalog {
	col := func(name string) CatalogColumn {
		return CatalogColumn{Name: name, TypeName: "VARCHAR", ColumnType: "varchar(2000)", DataType: "varchar", CharacterSet: "utf8mb4", Nullable: true}
	}
	table := func(name string) CatalogTable {
		return CatalogTable{
			Name:    name,
			Columns: []CatalogColumn{col("id"), col("v")},
			OrderBy: []string{"id"},
			Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
		}
	}
	return Catalog{Databases: map[string][]CatalogTable{"shop": {table("users"), table("notes")}}}
}

// filterRules loads a rules file for shop.users.v and shop.notes.v that applies
// scan_replace with config rules.toml, and returns the rules and the salt.
func filterRules(t *testing.T, config string) (*Rules, *Salt) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rules.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nrules:\n" +
		"  shop.users.v:\n    use: scan_replace\n    config: rules.toml\n" +
		"  shop.notes.v:\n    use: scan_replace\n    config: rules.toml\n"
	path := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path, DefaultRegistry())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return r, shapeSaltOf(t, shapeSalt)
}

// filterPlan resolves the rules with log (which may be nil).
func filterPlan(t *testing.T, r *Rules, salt *Salt, log *slog.Logger) *Plan {
	t.Helper()
	var plan *Plan
	var err error
	if log == nil {
		plan, err = r.Resolve(filterCatalog(), DefaultRegistry(), salt)
	} else {
		plan, err = r.Resolve(filterCatalog(), DefaultRegistry(), salt, log)
	}
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return plan
}

// filterTableFunc returns the transform of the table, as a dump gets it once per
// table.
func filterTableFunc(t *testing.T, plan *Plan, table string) func(row []sqlvalue.Value) error {
	t.Helper()
	cols := []sqlvalue.Column{{Name: "id", TypeName: "VARCHAR"}, {Name: "v", TypeName: "VARCHAR"}}
	fn, err := plan.Table("shop", table, cols)
	if err != nil {
		t.Fatal(err)
	}
	return fn
}

// filterRows applies fn to one row per value and returns the output values.
func filterRows(fn func(row []sqlvalue.Value) error, values []string) ([]string, error) {
	out := make([]string, len(values))
	for i, v := range values {
		row := []sqlvalue.Value{
			sqlvalue.NewValue("VARCHAR", []byte("1"), false),
			sqlvalue.NewValue("VARCHAR", []byte(v), false),
		}
		if err := fn(row); err != nil {
			return nil, err
		}
		out[i] = string(row[1].Bytes())
	}
	return out, nil
}

// filterApply is filterTableFunc and filterRows for a test, failing on error.
func filterApply(t *testing.T, plan *Plan, table string, values []string) []string {
	t.Helper()
	out, err := filterRows(filterTableFunc(t, plan, table), values)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const failingRuleFilter = `[[rules]]
id = "badfilter"
regex = '''[a-z]+@[a-z]+\.[a-z]+'''
filter = '''findMatch(finding["secret"], "(") == ""'''
`

const failingGlobalFilter = `filter = '''findMatch(finding["secret"], "(") == ""'''
[[rules]]
id = "badfilter"
regex = '''[a-z]+@[a-z]+\.[a-z]+'''
filter = '''findMatch(finding["secret"], "(") == ""'''
`

// A filter that fails to evaluate keeps the finding (the match is still
// replaced), warns once with the rule id and the filter kind, and never carries
// the value; the warning is logged once per rule and kind in one run, though
// two tables are read in parallel and many rows fail.
func TestScanReplaceFilterFailureWarnsOncePerRuleAndKind(t *testing.T) {
	const secret = "alice@example.com"
	values := []string{secret, "mail " + secret + " now", secret + " " + secret}
	r, salt := filterRules(t, failingRuleFilter)
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	plan := filterPlan(t, r, salt, log)

	// Sequential rows of one table.
	got := filterApply(t, plan, "users", values)
	for i, v := range got {
		if v == values[i] || strings.Contains(v, secret) {
			t.Errorf("row %d: %q was not replaced (finding dropped)", i, v)
		}
	}
	// Both tables in parallel.
	funcs := map[string]func([]sqlvalue.Value) error{
		"users": filterTableFunc(t, plan, "users"),
		"notes": filterTableFunc(t, plan, "notes"),
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for _, fn := range funcs {
		for range 4 {
			wg.Go(func() {
				for range 10 {
					if _, err := filterRows(fn, values); err != nil {
						errs <- err
						return
					}
				}
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	out := logs.String()
	if n := strings.Count(out, "filter expression failed"); n != 1 {
		t.Errorf("%d warnings, want 1:\n%s", n, out)
	}
	for _, want := range []string{"rule=badfilter", "filter=rule"} {
		if !strings.Contains(out, want) {
			t.Errorf("warning %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, secret) {
		t.Errorf("warning contains the scanned value: %q", out)
	}
}

// The rule filter and the global filter of one rule warn once each, still once
// however many values fail.
func TestScanReplaceFilterFailureWarnsPerKind(t *testing.T) {
	r, salt := filterRules(t, failingGlobalFilter)
	var logs strings.Builder
	plan := filterPlan(t, r, salt, slog.New(slog.NewTextHandler(&logs, nil)))

	for range 3 {
		filterApply(t, plan, "users", []string{"alice@example.com"})
	}
	out := logs.String()
	if n := strings.Count(out, "filter expression failed"); n != 2 {
		t.Errorf("%d warnings, want 2:\n%s", n, out)
	}
	for _, want := range []string{"rule=badfilter", "filter=global", "filter=rule"} {
		if !strings.Contains(out, want) {
			t.Errorf("warning %q does not contain %q", out, want)
		}
	}
}

// The logger changes only the logs: the output values and the usage counts are
// the same with and without it, whether the filter fails or drops the match.
func TestScanReplaceLoggerDoesNotChangeTheOutput(t *testing.T) {
	type filterCase struct {
		config  string
		dropped bool
	}
	drops := `[[rules]]
id = "drop"
regex = '''[a-z]+@[a-z]+\.[a-z]+'''
filter = '''true'''
`
	cases := map[string]filterCase{
		"failing filter keeps the finding": {config: failingRuleFilter},
		"filter that drops the match":      {config: drops, dropped: true},
	}
	values := []string{"alice@example.com", "mail bob@example.com now"}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r1, salt1 := filterRules(t, tc.config)
			r2, _ := filterRules(t, tc.config)
			var logs strings.Builder
			withLog := filterPlan(t, r1, salt1, slog.New(slog.NewTextHandler(&logs, nil)))
			without := filterPlan(t, r2, salt1, nil)

			for _, table := range []string{"users", "notes"} {
				gotWith := filterApply(t, withLog, table, values)
				gotWithout := filterApply(t, without, table, values)
				if !reflect.DeepEqual(gotWith, gotWithout) {
					t.Errorf("table %s: with logger %q, without %q", table, gotWith, gotWithout)
				}
				for i, in := range values {
					dropped := gotWithout[i] == in
					if dropped != tc.dropped {
						t.Errorf("table %s row %d %q = %q, dropped = %v, want %v", table, i, in, gotWithout[i], dropped, tc.dropped)
					}
				}
			}
			if !reflect.DeepEqual(withLog.Usage(), without.Usage()) {
				t.Errorf("usage with logger %+v, without %+v", withLog.Usage(), without.Usage())
			}
			if tc.dropped && strings.Contains(logs.String(), "filter expression failed") {
				t.Errorf("a filter that succeeds warned:\n%s", logs.String())
			}
		})
	}
}
