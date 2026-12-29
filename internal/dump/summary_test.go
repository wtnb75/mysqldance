package dump

import (
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/naming"
)

// Tests of the summary of the difference to an earlier dump (B-131).

const rowsHeader = "INSERT INTO `t` VALUES\n"

// rowsFile is a data file of the given rows, with the rows' separators as the
// writer sets them: "," between rows, ";" after the last one.
func rowsFile(rows ...string) string {
	if len(rows) == 0 {
		return "-- no rows\n"
	}
	var b strings.Builder
	b.WriteString(rowsHeader)
	for i, r := range rows {
		b.WriteString(r)
		if i == len(rows)-1 {
			b.WriteString(";\n")
		} else {
			b.WriteString(",\n")
		}
	}
	return b.String()
}

func writeAll(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// stageAll stages the files under temporary names, as a run does before the
// commit, and returns the stage.
func stageAll(t *testing.T, dir string, files map[string]string) *stage {
	t.Helper()
	st := &stage{dir: dir}
	t.Cleanup(func() { _ = st.discard() })
	for name, body := range files {
		err := st.create(filepath.Join(dir, name), func(w io.Writer) error {
			_, err := io.WriteString(w, body)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return st
}

type unitWant struct {
	DB            string
	Kind          naming.Kind
	Table         string
	Status        UnitStatus
	Added, Remove int64
	Before, After int
}

func gotUnits(s Summary) []unitWant {
	var out []unitWant
	for _, u := range s.Units {
		out = append(out, unitWant{u.DB, u.Kind, u.Table, u.Status, u.Added, u.Removed, u.FilesBefore, u.FilesAfter})
	}
	return out
}

func TestSummarizeReportsEachUnitWithItsStatusAndCounts(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"orders", "users", "coupons"})
	writeAll(t, dir, map[string]string{
		plan.SchemaFile():         "CREATE TABLE a;\nCREATE TABLE b;\n",
		plan.DataFile("orders"):   rowsFile("(1)", "(2)", "(3)"),
		plan.DataFile("users"):    rowsFile("(1)"),
		plan.DataFile("dropped"):  rowsFile("(1)", "(2)"),
		plan.ConstraintsFile():    "ALTER TABLE x;\n",
		"unrelated-file-name.txt": "not ours\n",
	})
	st := stageAll(t, dir, map[string]string{
		plan.SchemaFile():        "CREATE TABLE a;\nCREATE TABLE c;\nCREATE TABLE d;\n",
		plan.DataFile("orders"):  rowsFile("(1)", "(3)", "(4)", "(5)"),
		plan.DataFile("users"):   rowsFile("(1)"),
		plan.DataFile("coupons"): rowsFile("(7)", "(8)"),
		plan.ConstraintsFile():   "ALTER TABLE x;\n",
	})
	sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{
		{"shop", naming.KindSchema, "", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindData, "coupons", StatusAdded, 2, 0, 0, 1},
		{"shop", naming.KindData, "dropped", StatusRemoved, 0, 2, 1, 0},
		{"shop", naming.KindData, "orders", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindData, "users", StatusUnchanged, 0, 0, 1, 1},
		{"shop", naming.KindConstraints, "", StatusUnchanged, 0, 0, 1, 1},
	}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units:\n got %+v\nwant %+v", got, want)
	}
	for _, u := range sum.Units {
		if !u.Exact {
			t.Errorf("unit %s/%s is not exact", u.Kind, u.Table)
		}
	}
}

// A row that moves from the end of an INSERT to the middle changes its
// separator but not its content, so it is no change.
func TestSummarizeIgnoresRowSeparatorsInData(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("d", []string{"t"})
	writeAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(1)", "(2)")})
	st := stageAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(1)", "(2)", "(3)")})
	sum, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{{"d", naming.KindData, "t", StatusChanged, 1, 0, 1, 1}}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units: got %+v, want %+v", got, want)
	}
}

// The order of the result is the order of the databases by name, then of the
// kinds, then of the file names, whatever the order of the arguments.
func TestSummarizeOrdersByDatabaseKindAndName(t *testing.T) {
	dir := t.TempDir()
	pa := naming.NewPlan("a", []string{"t1", "t2"})
	pb := naming.NewPlan("b", []string{"t1"})
	files := map[string]string{
		pb.SchemaFile(): "x\n", pb.DataFile("t1"): rowsFile("(1)"),
		pa.SchemaFile(): "x\n", pa.DataFile("t1"): rowsFile("(1)"), pa.DataFile("t2"): rowsFile("(1)"),
		pa.TriggersFile(): "x\n",
	}
	st := stageAll(t, dir, files)
	plans := map[string]*naming.Plan{"a": pa, "b": pb}
	var first []unitWant
	for _, dbs := range [][]string{{"a", "b"}, {"b", "a"}} {
		sum, err := summarize(context.Background(), dir, dbs, plans, st.files)
		if err != nil {
			t.Fatal(err)
		}
		got := gotUnits(sum)
		if first == nil {
			first = got
		} else if !reflect.DeepEqual(got, first) {
			t.Errorf("order depends on the order of the databases:\n%+v\n%+v", first, got)
		}
	}
	var keys []string
	for _, u := range first {
		keys = append(keys, u.DB+"/"+string(u.Kind)+"/"+u.Table)
	}
	want := []string{"a/schema/", "a/data/t1", "a/data/t2", "a/triggers/", "b/schema/", "b/data/t1"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("order = %v, want %v", keys, want)
	}
}

// An empty or missing earlier dump makes every unit added.
func TestSummarizeOfAFirstRunIsAllAdded(t *testing.T) {
	plan := naming.NewPlan("d", []string{"t"})
	dir := t.TempDir()
	st := stageAll(t, dir, map[string]string{plan.SchemaFile(): "a\nb\n", plan.DataFile("t"): rowsFile("(1)", "(2)", "(3)")})
	sum, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{
		{"d", naming.KindSchema, "", StatusAdded, 2, 0, 0, 1},
		{"d", naming.KindData, "t", StatusAdded, 3, 0, 0, 1},
	}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units: got %+v, want %+v", got, want)
	}
}

// A table that goes from one file to several (--rows-per-file) is one unit
// with the same rows: no row is added or removed, only the file count differs.
func TestSummarizeSplittingATableIsChangedWithoutRowCounts(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("d", []string{"t"})
	writeAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(1)", "(2)", "(3)", "(4)")})
	parts := plan.DataFileParts("t", 2)
	st := stageAll(t, dir, map[string]string{
		parts[0]: "INSERT INTO `t` VALUES\n(1),\n(2);\n",
		parts[1]: "INSERT INTO `t` VALUES\n(3),\n(4);\n",
	})
	sum, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{{"d", naming.KindData, "t", StatusChanged, 0, 0, 1, 2}}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units: got %+v, want %+v", got, want)
	}
	if !sum.Units[0].Exact {
		t.Error("the unit is not exact")
	}
}

// Files whose size is a multiple of the comparison buffer end exactly at a
// buffer boundary: equal ones are unchanged, and one differing in the last
// byte is changed.
func TestSummarizeFilesOfBufferSize(t *testing.T) {
	plan := naming.NewPlan("d", nil)
	body := strings.Repeat("x", 64<<10-1) + "\n"
	for _, tc := range []struct {
		name, after string
		want        UnitStatus
	}{
		{"same", body, StatusUnchanged},
		{"last byte", body[:len(body)-2] + "y\n", StatusChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeAll(t, dir, map[string]string{plan.SchemaFile(): body})
			st := stageAll(t, dir, map[string]string{plan.SchemaFile(): tc.after})
			sum, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files)
			if err != nil {
				t.Fatal(err)
			}
			if len(sum.Units) != 1 || sum.Units[0].Status != tc.want {
				t.Errorf("units = %+v, want one %s", sum.Units, tc.want)
			}
		})
	}
}

func TestSummarizeLeavesBothDirectoriesAsTheyWere(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("d", []string{"t"})
	writeAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(1)")})
	st := stageAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(2)")})
	list := func() []string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	before := list()
	if _, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files); err != nil {
		t.Fatal(err)
	}
	if after := list(); !reflect.DeepEqual(before, after) {
		t.Errorf("directory changed: %v -> %v", before, after)
	}
	b, err := os.ReadFile(filepath.Join(dir, plan.DataFile("t")))
	if err != nil || string(b) != rowsFile("(1)") {
		t.Errorf("the earlier file changed: %q, %v", b, err)
	}
}

func TestSummarizeFailsWhenTheContextIsCanceled(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("d", []string{"t"})
	writeAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(1)")})
	st := stageAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(2)")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := summarize(ctx, dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files); err == nil {
		t.Fatal("want an error for a canceled context")
	}
}

func TestSummarizeFailsWhenAnEarlierFileCannotBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("file permissions do not stop root")
	}
	dir := t.TempDir()
	plan := naming.NewPlan("d", []string{"t"})
	writeAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(1)")})
	if err := os.Chmod(filepath.Join(dir, plan.DataFile("t")), 0); err != nil {
		t.Fatal(err)
	}
	st := stageAll(t, dir, map[string]string{plan.DataFile("t"): rowsFile("(2)")})
	if _, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files); err == nil {
		t.Fatal("want an error for an unreadable earlier file")
	}
}

// A removed data unit shows the table spelling of the earlier dump, also when
// that spelling is shortened (B-297).
func TestSummarizeRemovedShortenedTableShowsEarlierSpelling(t *testing.T) {
	db, table := "shop", strings.Repeat("t", 300)
	plan := naming.NewPlan(db, []string{table})
	component := plan.TableComponent(table, 1)
	if component == table {
		t.Fatal("the test needs the table part to be shortened")
	}
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{plan.DataFile(table): rowsFile("(1)", "(2)")})
	sum, err := summarize(context.Background(), dir, []string{db}, map[string]*naming.Plan{db: plan}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{{db, naming.KindData, component, StatusRemoved, 0, 2, 1, 0}}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units:\n got %+v\nwant %+v", got, want)
	}
}

// Two different tables stay two units even when their shortened table parts
// share their head, and switching to the case-safe escape keeps the two
// spellings as separate units (B-297).
func TestSummarizeKeepsDifferentTablesAndCaseSafeSpellingsApart(t *testing.T) {
	t.Run("same head, different table", func(t *testing.T) {
		db := "shop"
		base := strings.Repeat("t", 300)
		t1, t2 := base+"a", base+"b"
		plan := naming.NewPlan(db, []string{t1, t2})
		c1, c2 := plan.TableComponent(t1, 1), plan.TableComponent(t2, 1)
		if len(c1) < 16 || len(c2) < 16 || c1 == c2 || c1[:len(c1)-16] != c2[:len(c2)-16] {
			t.Fatalf("the test needs shortened table parts with the same head: %q, %q", c1, c2)
		}
		dir := t.TempDir()
		writeAll(t, dir, map[string]string{
			plan.DataFile(t1): rowsFile("(1)"),
			plan.DataFile(t2): rowsFile("(1)"),
		})
		st := stageAll(t, dir, map[string]string{
			plan.DataFile(t1): rowsFile("(1)", "(2)"),
			plan.DataFile(t2): rowsFile("(1)"),
		})
		sum, err := summarize(context.Background(), dir, []string{db}, map[string]*naming.Plan{db: plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		got := gotUnits(sum)
		if len(got) != 2 {
			t.Fatalf("units = %+v, want two data units", got)
		}
		byTable := map[string]unitWant{}
		for _, u := range got {
			byTable[u.Table] = u
		}
		want := []unitWant{
			{db, naming.KindData, c1, StatusChanged, 1, 0, 1, 1},
			{db, naming.KindData, c2, StatusUnchanged, 0, 0, 1, 1},
		}
		for _, w := range want {
			if u, ok := byTable[w.Table]; !ok || u != w {
				t.Errorf("unit %s = %+v (present %v), want %+v", w.Table, u, ok, w)
			}
		}
	})

	t.Run("case-safe switch", func(t *testing.T) {
		db, table := "Shop", "Orders"
		plain := naming.NewPlan(db, []string{table})
		safe := naming.NewPlanCaseSafe(db, []string{table}, true)
		dir := t.TempDir()
		writeAll(t, dir, map[string]string{
			plain.SchemaFile():    "a\nb\n",
			plain.DataFile(table): rowsFile("(1)", "(2)"),
		})
		st := stageAll(t, dir, map[string]string{
			safe.SchemaFile():    "a\nb\n",
			safe.DataFile(table): rowsFile("(1)", "(2)", "(3)"),
		})
		sum, err := summarize(context.Background(), dir, []string{db}, map[string]*naming.Plan{db: safe}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		want := []unitWant{
			{db, naming.KindSchema, "", StatusAdded, 2, 0, 0, 1},
			{db, naming.KindSchema, "", StatusRemoved, 0, 2, 1, 0},
			{db, naming.KindData, naming.EscapeNameCaseSafe(table), StatusAdded, 3, 0, 0, 1},
			{db, naming.KindData, naming.EscapeName(table), StatusRemoved, 0, 2, 1, 0},
		}
		if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
			t.Errorf("units:\n got %+v\nwant %+v", got, want)
		}
	})
}

// JSON Lines rows are compared by lines (one line is one record), and
// schema.json, which JSON indents over several lines, by its lines; the row
// counts of a table are those of the same change written as SQL (B-301).
func TestSummarizeJSONLCountsAndMatchesSQL(t *testing.T) {
	type pair struct{ before, after string }
	sqlPlan := naming.NewPlan("shop", []string{"orders", "users"})
	jsonlPlan := naming.NewPlanWith("shop", []string{"orders", "users"}, naming.PlanOptions{JSONL: true})
	run := func(plan *naming.Plan, schema, orders, users pair) []unitWant {
		t.Helper()
		dir := t.TempDir()
		writeAll(t, dir, map[string]string{
			plan.SchemaFile():       schema.before,
			plan.DataFile("orders"): orders.before,
			plan.DataFile("users"):  users.before,
		})
		st := stageAll(t, dir, map[string]string{
			plan.SchemaFile():       schema.after,
			plan.DataFile("orders"): orders.after,
			plan.DataFile("users"):  users.after,
		})
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range sum.Units {
			if !u.Exact {
				t.Errorf("unit %s/%s is not exact", u.Kind, u.Table)
			}
		}
		return gotUnits(sum)
	}
	sql := run(sqlPlan,
		pair{"CREATE TABLE a;\nCREATE TABLE b;\n", "CREATE TABLE a;\nCREATE TABLE b;\nCREATE TABLE c;\n"},
		pair{rowsFile("(1)", "(2)"), rowsFile("(1)", "(3)", "(4)")},
		pair{rowsFile("(1)"), rowsFile("(1)")},
	)
	jsonl := run(jsonlPlan,
		pair{"{\n  \"tables\": [\n    \"a\"\n  ]\n}\n", "{\n  \"tables\": [\n    \"a\",\n    \"b\"\n  ]\n}\n"},
		pair{"{\"id\":1}\n{\"id\":2}\n", "{\"id\":1}\n{\"id\":3}\n{\"id\":4}\n"},
		pair{"{\"id\":1}\n", "{\"id\":1}\n"},
	)
	wantSQL := []unitWant{
		{"shop", naming.KindSchema, "", StatusChanged, 1, 0, 1, 1},
		{"shop", naming.KindData, "orders", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindData, "users", StatusUnchanged, 0, 0, 1, 1},
	}
	wantJSONL := []unitWant{
		{"shop", naming.KindSchemaJSON, "", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindDataJSONL, "orders", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindDataJSONL, "users", StatusUnchanged, 0, 0, 1, 1},
	}
	if !reflect.DeepEqual(sql, wantSQL) {
		t.Errorf("SQL units:\n got %+v\nwant %+v", sql, wantSQL)
	}
	if !reflect.DeepEqual(jsonl, wantJSONL) {
		t.Errorf("JSON Lines units:\n got %+v\nwant %+v", jsonl, wantJSONL)
	}
	// The row counts of the data tables match, table by table.
	for i := 1; i < 3; i++ {
		if sql[i].Table != jsonl[i].Table || sql[i].Added != jsonl[i].Added || sql[i].Remove != jsonl[i].Remove ||
			sql[i].Status != jsonl[i].Status {
			t.Errorf("unit %d: SQL %+v differs from JSON Lines %+v", i, sql[i], jsonl[i])
		}
	}
}

// A table split into parts by --rows-per-file is one unit of kind data-jsonl
// (B-301).
func TestSummarizeJSONLSplitFilesAreOneUnit(t *testing.T) {
	plan := naming.NewPlanWith("d", []string{"t"}, naming.PlanOptions{JSONL: true})
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{
		plan.DataFile("t"): "{\"id\":1}\n{\"id\":2}\n{\"id\":3}\n{\"id\":4}\n",
	})
	parts := plan.DataFileParts("t", 2)
	st := stageAll(t, dir, map[string]string{
		parts[0]: "{\"id\":1}\n{\"id\":2}\n",
		parts[1]: "{\"id\":3}\n{\"id\":4}\n",
	})
	sum, err := summarize(context.Background(), dir, []string{"d"}, map[string]*naming.Plan{"d": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{{"d", naming.KindDataJSONL, "t", StatusChanged, 0, 0, 1, 2}}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units: got %+v, want %+v", got, want)
	}
	if !sum.Units[0].Exact {
		t.Error("the unit is not exact")
	}
}

// Switching --format between sql and jsonl makes the units of the earlier
// format removed and those of the new one added (B-301).
func TestSummarizeSwitchesBetweenSQLAndJSONL(t *testing.T) {
	sqlPlan := naming.NewPlan("shop", []string{"t"})
	jsonlPlan := naming.NewPlanWith("shop", []string{"t"}, naming.PlanOptions{JSONL: true})
	sqlFiles := map[string]string{
		sqlPlan.SchemaFile():  "CREATE TABLE t (id INT);\n",
		sqlPlan.DataFile("t"): rowsFile("(1)", "(2)"),
	}
	jsonlFiles := map[string]string{
		jsonlPlan.SchemaFile():  "{\n  \"database\": \"shop\"\n}\n",
		jsonlPlan.DataFile("t"): "{\"id\":1}\n{\"id\":2}\n",
	}
	t.Run("sql to jsonl", func(t *testing.T) {
		dir := t.TempDir()
		writeAll(t, dir, sqlFiles)
		st := stageAll(t, dir, jsonlFiles)
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": jsonlPlan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		want := []unitWant{
			{"shop", naming.KindSchema, "", StatusRemoved, 0, 1, 1, 0},
			{"shop", naming.KindData, "t", StatusRemoved, 0, 2, 1, 0},
			{"shop", naming.KindSchemaJSON, "", StatusAdded, 3, 0, 0, 1},
			{"shop", naming.KindDataJSONL, "t", StatusAdded, 2, 0, 0, 1},
		}
		if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
			t.Errorf("units:\n got %+v\nwant %+v", got, want)
		}
	})
	t.Run("jsonl to sql", func(t *testing.T) {
		dir := t.TempDir()
		writeAll(t, dir, jsonlFiles)
		st := stageAll(t, dir, sqlFiles)
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": sqlPlan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		want := []unitWant{
			{"shop", naming.KindSchema, "", StatusAdded, 1, 0, 0, 1},
			{"shop", naming.KindData, "t", StatusAdded, 2, 0, 0, 1},
			{"shop", naming.KindSchemaJSON, "", StatusRemoved, 0, 3, 1, 0},
			{"shop", naming.KindDataJSONL, "t", StatusRemoved, 0, 2, 1, 0},
		}
		if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
			t.Errorf("units:\n got %+v\nwant %+v", got, want)
		}
	})
}

// The summary of a compressed JSON Lines dump gives the same units and counts
// as the uncompressed one (B-300, B-301).
func TestSummarizeJSONLGzipMatchesUncompressed(t *testing.T) {
	plainPlan := naming.NewPlanWith("shop", []string{"orders", "users"}, naming.PlanOptions{JSONL: true})
	gzPlan := naming.NewPlanWith("shop", []string{"orders", "users"}, naming.PlanOptions{JSONL: true, Gzip: true})
	before := map[string]string{
		plainPlan.SchemaFile():       "{\n  \"database\": \"shop\"\n}\n",
		plainPlan.DataFile("orders"): "{\"id\":1}\n{\"id\":2}\n{\"id\":3}\n",
		plainPlan.DataFile("users"):  "{\"id\":1}\n",
	}
	after := map[string]string{
		plainPlan.SchemaFile():       "{\n  \"database\": \"shop\",\n  \"extra\": true\n}\n",
		plainPlan.DataFile("orders"): "{\"id\":1}\n{\"id\":3}\n{\"id\":4}\n{\"id\":5}\n",
		plainPlan.DataFile("users"):  "{\"id\":1}\n",
	}
	run := func(plan *naming.Plan, compressed bool) []unitWant {
		t.Helper()
		dir := t.TempDir()
		beforeFiles := map[string]string{}
		afterFiles := map[string]string{}
		for name, body := range before {
			if compressed {
				beforeFiles[name+".gz"] = gzipText(t, body, gzip.DefaultCompression)
			} else {
				beforeFiles[name] = body
			}
		}
		for name, body := range after {
			if compressed {
				afterFiles[name+".gz"] = body
			} else {
				afterFiles[name] = body
			}
		}
		writeAll(t, dir, beforeFiles)
		var st *stage
		if compressed {
			st = stageAllGzip(t, dir, afterFiles)
		} else {
			st = stageAll(t, dir, afterFiles)
		}
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range sum.Units {
			if !u.Exact {
				t.Errorf("%s/%s is not exact", u.Kind, u.Table)
			}
		}
		return gotUnits(sum)
	}
	want := []unitWant{
		{"shop", naming.KindSchemaJSON, "", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindDataJSONL, "orders", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindDataJSONL, "users", StatusUnchanged, 0, 0, 1, 1},
	}
	if got := run(plainPlan, false); !reflect.DeepEqual(got, want) {
		t.Errorf("plain units:\n got %+v\nwant %+v", got, want)
	}
	if got := run(gzPlan, true); !reflect.DeepEqual(got, want) {
		t.Errorf("gzip units:\n got %+v\nwant %+v", got, want)
	}
}
