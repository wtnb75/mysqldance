package source

import (
	"context"
	"strings"
	"testing"
)

func TestParseWhereSpec(t *testing.T) {
	db, table, cond, err := ParseWhereSpec("shop.orders=created_at >= '2026-01-01' AND kind = 'a=b'")
	if err != nil {
		t.Fatal(err)
	}
	if db != "shop" || table != "orders" || cond != "created_at >= '2026-01-01' AND kind = 'a=b'" {
		t.Errorf("got %q %q %q", db, table, cond)
	}
}

// A bad spec is an error that never repeats the condition.
func TestParseWhereSpecErrorsDoNotEchoTheCondition(t *testing.T) {
	for _, spec := range []string{
		"nodot=SECRET > 1",
		"db.=SECRET > 1",
		".t=SECRET > 1",
		"db.t=",
		"db.t=   ",
		"db.t SECRET > 1",
	} {
		_, _, _, err := ParseWhereSpec(spec)
		if err == nil {
			t.Errorf("%q: no error", spec)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q: error echoes the condition: %v", spec, err)
		}
	}
}

// Bad specs fail before any connection is made, naming only DB.TABLE.
func TestOpenRejectsBadWhereSpecs(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		want []string
	}{
		{"other database", Config{Where: []string{"other.t=SECRET = 1"}}, []string{`"other.t"`}},
		{"no equals", Config{Where: []string{"db1.t"}}, []string{"DB.TABLE=CONDITION"}},
		{"twice", Config{Where: []string{"db1.t=SECRET = 1", "db1.t=SECRET = 2"}}, []string{`"db1.t"`, "more than once"}},
		{"excluded", Config{Where: []string{"db1.t=SECRET = 1"}, ExcludeTables: []string{"db1.t"}}, []string{`"db1.t"`, "exclude"}},
		{"no data", Config{Where: []string{"db1.t=SECRET = 1"}, NoDataTables: []string{"db1.t"}}, []string{`"db1.t"`, "no-data"}},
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
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: error echoes the condition: %v", tt.name, err)
		}
	}
}

func TestRowsQueryWhere(t *testing.T) {
	s := &Snapshot{name: "db"}
	ti := reorderTable(nil)
	ti.Reorder = nil
	ti.Where = "id <= 10"
	q, err := s.rowsQuery(ti)
	if err != nil || !strings.Contains(q, " FROM `db`.`t` WHERE (id <= 10) ORDER BY ") {
		t.Errorf("query = %q, %v", q, err)
	}
	ti.OrderBy, ti.OrderByTypes = nil, nil
	if q, err = s.rowsQuery(ti); err != nil || !strings.HasSuffix(q, " WHERE (id <= 10)") {
		t.Errorf("without a key: query = %q, %v", q, err)
	}
	ti.Where = ""
	if q, err = s.rowsQuery(ti); err != nil || strings.Contains(q, "WHERE") {
		t.Errorf("no condition: query = %q, %v", q, err)
	}
}

func TestWhereTablesIsMarked(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE a (id INT PRIMARY KEY)", "CREATE TABLE b (id INT PRIMARY KEY)",
		"INSERT INTO a VALUES (1), (2), (3)", "INSERT INTO b VALUES (1), (2), (3)",
	)
	cfg.Where = []string{db + ".a=id <= 2"}
	s := openSnapshot(t, cfg, db)
	ctx := context.Background()
	tables, _, err := s.Tables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ti := range tables {
		rows, err := s.Rows(ctx, ti)
		if err != nil {
			t.Fatal(err)
		}
		switch ti.Name {
		case "a":
			if ti.Where != "id <= 2" || len(rows) != 2 {
				t.Errorf("a: where %q, %d rows", ti.Where, len(rows))
			}
		case "b":
			if ti.Where != "" || len(rows) != 3 {
				t.Errorf("b: where %q, %d rows", ti.Where, len(rows))
			}
		}
	}
}

// A condition the server rejects, a table that is not there and a view all
// fail in Open; the error has the table and the server's error number but not
// the condition.
func TestOpenChecksWhereOnTheServer(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE t (id INT PRIMARY KEY)", "CREATE VIEW v AS SELECT id FROM t")
	for _, spec := range []string{
		db + ".t=SECRET ===",
		db + ".t=SECRET_COLUMN = 1",
		db + ".nope=id = 1",
		db + ".v=id = 1",
	} {
		cfg.Where = []string{spec}
		_, err := Open(context.Background(), cfg, db)
		if err == nil {
			t.Errorf("%q: Open succeeded", spec)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q: error echoes the condition: %v", spec, err)
		}
	}
}
