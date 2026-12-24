package source

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/finding"
	"mysqldance/internal/naming"
)

func TestCaseNameFindingsOfFoldingServer(t *testing.T) {
	// The names cannot collide on such a server, so they are not looked at.
	dbs := []databaseTables{{name: "d", tables: []string{"B", "b"}}}
	for _, lctn := range []int{1, 2} {
		fs := caseNameFindings(lctn, false, dbs)
		if len(fs) != 1 || fs[0].ID != "C10" || fs[0].Severity != finding.Info || fs[0].Scope != finding.Server {
			t.Errorf("lower_case_table_names=%d: %+v, want one server info", lctn, fs)
		}
	}
}

func TestCaseNameFindingsCollisionIsTheOneOfTheDump(t *testing.T) {
	dbs := []databaseTables{{name: "d", tables: []string{"A", "B", "a", "b", "c"}}}
	fs := caseNameFindings(0, false, dbs)
	if len(fs) != 2 {
		t.Fatalf("got %+v, want two collisions", fs)
	}
	// The message is the one of naming.Claim, which the dump stops with.
	plan := naming.NewPlanWith("d", dbs[0].tables, naming.PlanOptions{})
	seen := map[string]string{}
	var want []string
	for _, tb := range dbs[0].tables {
		if err := naming.Claim(seen, plan.DataFile(tb), tableFileOf("d", tb)); err != nil {
			want = append(want, err.Error())
		}
	}
	for i, f := range fs {
		if f.ID != "C10" || f.Severity != finding.Error || f.Scope != finding.Table || f.Message != want[i] {
			t.Errorf("finding %d = %+v, want message %q", i, f, want[i])
		}
		if !reflect.DeepEqual(f.Recommend, []string{"--case-safe-names"}) {
			t.Errorf("recommend = %v", f.Recommend)
		}
	}
	if fs[0].Object != "d.a" || fs[1].Object != "d.b" {
		t.Errorf("objects = %q, %q", fs[0].Object, fs[1].Object)
	}
}

func TestCaseNameFindingsAcrossDatabases(t *testing.T) {
	fs := caseNameFindings(0, false, []databaseTables{{name: "D"}, {name: "d"}})
	if len(fs) != 1 || fs[0].Scope != finding.Database || fs[0].Object != "d" || !strings.Contains(fs[0].Message, "collides case-insensitively") {
		t.Errorf("got %+v, want the collision of the schema files", fs)
	}
}

func TestCaseNameFindingsNoCollision(t *testing.T) {
	if fs := caseNameFindings(0, false, []databaseTables{{name: "d", tables: []string{"a", "b"}}}); len(fs) != 0 {
		t.Errorf("got %+v, want none", fs)
	}
}

// With --case-safe-names the dump writes different files for names that differ
// only in case, so there is nothing to report.
func TestCaseNameFindingsWithCaseSafeNames(t *testing.T) {
	dbs := []databaseTables{{name: "D", tables: []string{"A", "a"}}, {name: "d", tables: []string{"A", "a"}}}
	if fs := caseNameFindings(0, true, dbs); len(fs) != 0 {
		t.Errorf("got %+v, want none", fs)
	}
}

// A collision that is left with --case-safe-names (here the same name twice,
// which no server lists) is still an error, without recommending the flag.
func TestCaseNameFindingsCollisionWithCaseSafeNames(t *testing.T) {
	fs := caseNameFindings(0, true, []databaseTables{{name: "d", tables: []string{"a", "a"}}})
	if len(fs) != 1 || fs[0].Severity != finding.Error || len(fs[0].Recommend) != 0 {
		t.Errorf("got %+v, want one error without a recommendation", fs)
	}
}

func TestLargeTableFindings(t *testing.T) {
	tables := []tableRow{
		{name: "atthreshold", typ: "BASE TABLE", rows: 100},
		{name: "big", typ: "BASE TABLE", rows: 101},
		{name: "keyed", typ: "BASE TABLE", rows: 101},
		{name: "nullablekey", typ: "BASE TABLE", rows: 101},
		{name: "v", typ: "VIEW", rows: 101},
	}
	columns := map[string][]columnRow{
		"keyed":       {{name: "id"}},
		"nullablekey": {{name: "id", nullable: true}},
	}
	keys := map[string]map[string][]string{
		"keyed":       {"PRIMARY": {"id"}},
		"nullablekey": {"u": {"id"}},
	}
	fs := largeTableFindings(tables, columns, keys, 100)
	if len(fs) != 2 || fs[0].Object != "big" || fs[1].Object != "nullablekey" {
		t.Fatalf("got %+v, want big and nullablekey", fs)
	}
	f := fs[0]
	if f.ID != "C13" || f.Severity != finding.Warn || f.Scope != finding.Table || f.Message != largeTableMessage("big", 101) {
		t.Errorf("got %+v", f)
	}
}

func TestCharsetFindingIsSortedAndStable(t *testing.T) {
	a := []columnCharset{
		{"utf8mb4", "utf8mb4_bin"}, {"", ""}, {"latin1", "latin1_swedish_ci"}, {"utf8mb4", "utf8mb4_0900_ai_ci"}, {"latin1", "latin1_swedish_ci"},
	}
	b := []columnCharset{a[4], a[3], a[2], a[1], a[0]}
	fs := charsetFindings("d", a)
	if len(fs) != 1 {
		t.Fatalf("got %+v", fs)
	}
	f := fs[0]
	want := "character sets of the columns: latin1, utf8mb4; collations: latin1_swedish_ci, utf8mb4_0900_ai_ci, utf8mb4_bin"
	if f.ID != "C16" || f.Severity != finding.Info || f.Scope != finding.Database || f.Object != "d" || f.Message != want {
		t.Errorf("got %+v, want %q", f, want)
	}
	if again := charsetFindings("d", b); !reflect.DeepEqual(fs, again) {
		t.Errorf("the order of the columns changed the result: %+v != %+v", fs, again)
	}
	if fs := charsetFindings("d", []columnCharset{{"", ""}}); len(fs) != 0 {
		t.Errorf("a database without a character column: %+v", fs)
	}
}

// C08 (show_create_table_verbosity) was rejected: it is always ok (design
// document, section 13.4), so no code makes a result with that ID.
func TestNoCheckIsC08(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"C08"`) {
			t.Errorf("%s makes a C08 result", e.Name())
		}
	}
}
