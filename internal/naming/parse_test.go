package naming

import (
	"strings"
	"testing"
)

func TestParseFile(t *testing.T) {
	long := strings.Repeat("x", 300)
	cases := []struct {
		name string
		file string
		want ParsedFile
		ok   bool
	}{
		{"schema", "shop.00-schema.sql", ParsedFile{DB: "shop", Kind: KindSchema}, true},
		{"data", "shop.10-data.orders.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "orders"}, true},
		{"part", "shop.10-data.orders.0002.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "orders", Part: 2}, true},
		{"wide part", "shop.10-data.orders.12345.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "orders", Part: 12345}, true},
		{"numeric table name", "shop.10-data.0001.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "0001"}, true},
		{"numeric table with part", "shop.10-data.0001.0003.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "0001", Part: 3}, true},
		{"escaped table", "shop.10-data.a%2Eb.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "a%2Eb"}, true},
		{"shortened table", "shop.10-data.abc~0123456789abcdef.0001.sql", ParsedFile{DB: "shop", Kind: KindData, Table: "abc~0123456789abcdef", Part: 1}, true},
		{"shortened db", "abc~0123456789abcdef.10-data.t.sql", ParsedFile{DB: "abc~0123456789abcdef", Kind: KindData, Table: "t"}, true},
		{"routines", "shop.15-routines.sql", ParsedFile{DB: "shop", Kind: KindRoutines}, true},
		{"views", "shop.17-views.sql", ParsedFile{DB: "shop", Kind: KindViews}, true},
		{"triggers", "shop.20-triggers.sql", ParsedFile{DB: "shop", Kind: KindTriggers}, true},
		{"events", "shop.25-events.sql", ParsedFile{DB: "shop", Kind: KindEvents}, true},
		{"constraints", "shop.90-constraints.sql", ParsedFile{DB: "shop", Kind: KindConstraints}, true},
		{"d1", "shop.d1.sql", ParsedFile{DB: "shop", Kind: KindD1}, true},
		{"long table", "shop.10-data." + long + ".sql", ParsedFile{DB: "shop", Kind: KindData, Table: long}, true},
		{"part too narrow", "shop.10-data.orders.12.sql", ParsedFile{}, false},
		{"part not a number", "shop.10-data.orders.abcd.sql", ParsedFile{}, false},
		{"part with ten digits", "shop.10-data.orders.1234567890.sql", ParsedFile{}, false},
		{"part zero", "shop.10-data.orders.0000.sql", ParsedFile{}, false},
		{"data infix and extension share the dot", "shop.10-data.sql", ParsedFile{}, false},
		{"data infix only", "shop.10-data.", ParsedFile{}, false},
		{"too many dots", "shop.10-data.a.0001.0002.sql", ParsedFile{}, false},
		{"empty table", "shop.10-data..sql", ParsedFile{}, false},
		{"no extension", "shop.10-data.orders", ParsedFile{}, false},
		{"unknown suffix", "shop.99-other.sql", ParsedFile{}, false},
		{"temp file", ".mysqldance-0001.tmp", ParsedFile{}, false},
		{"empty db", ".00-schema.sql", ParsedFile{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ParseFile(c.file)
			if ok != c.ok || got != c.want {
				t.Errorf("ParseFile(%q) = %+v, %v; want %+v, %v", c.file, got, ok, c.want, c.ok)
			}
		})
	}
}

// ParseFile is the inverse of the file name functions: every name a Plan
// produces is parsed back to its database part, kind, table part and number.
func TestParseFileInvertsPlanNames(t *testing.T) {
	longTable := strings.Repeat("t", 400)
	plan := NewPlan("shop", []string{"orders", longTable})
	check := func(file string, want ParsedFile) {
		t.Helper()
		got, ok := ParseFile(file)
		if !ok || got != want {
			t.Errorf("ParseFile(%q) = %+v, %v; want %+v", file, got, ok, want)
		}
	}
	db := plan.DBComponent()
	check(plan.SchemaFile(), ParsedFile{DB: db, Kind: KindSchema})
	check(plan.RoutinesFile(), ParsedFile{DB: db, Kind: KindRoutines})
	check(plan.ViewsFile(), ParsedFile{DB: db, Kind: KindViews})
	check(plan.TriggersFile(), ParsedFile{DB: db, Kind: KindTriggers})
	check(plan.EventsFile(), ParsedFile{DB: db, Kind: KindEvents})
	check(plan.ConstraintsFile(), ParsedFile{DB: db, Kind: KindConstraints})
	check(plan.D1File(), ParsedFile{DB: db, Kind: KindD1})
	check(plan.DataFile("orders"), ParsedFile{DB: db, Kind: KindData, Table: "orders"})
	for i, f := range plan.DataFileParts(longTable, 12000) {
		if i%4000 != 0 {
			continue
		}
		check(f, ParsedFile{DB: db, Kind: KindData, Table: plan.TableComponent(longTable, 12000), Part: i + 1})
	}
	if plan.TableComponent(longTable, 12000) == EscapeName(longTable) {
		t.Fatal("the table part was not shortened; the test does not cover shortened names")
	}
}
