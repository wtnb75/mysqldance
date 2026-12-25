package source

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/finding"
)

// columnsServer answers the query of the columns with rows and records every
// statement. Any other query returns no row.
type columnsServer struct {
	columnsQuery string
	rows         [][]driver.Value
	sent         []string
}

func (s *columnsServer) Connect(context.Context) (driver.Conn, error) { return &columnsConn{s}, nil }
func (s *columnsServer) Driver() driver.Driver                        { return nil }

type columnsConn struct{ s *columnsServer }

func (c *columnsConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *columnsConn) Close() error                        { return nil }
func (c *columnsConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c *columnsConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.s.sent = append(c.s.sent, q)
	if q == c.s.columnsQuery {
		return &columnsRows{rows: c.s.rows}, nil
	}
	return &columnsRows{}, nil
}

type columnsRows struct{ rows [][]driver.Value }

func (r *columnsRows) Columns() []string {
	return []string{"table", "name", "data_type", "column_type", "nullable", "extra", "charset"}
}
func (r *columnsRows) Close() error { return nil }
func (r *columnsRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

func columnsSnapshot(t *testing.T, rows [][]driver.Value) (*Snapshot, *columnsServer) {
	t.Helper()
	d, err := dialectFor("8.4.0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &columnsServer{columnsQuery: d.columns, rows: rows}
	db := sql.OpenDB(srv)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &Snapshot{name: "shop", conn: conn, dialect: d}, srv
}

func TestUnassignedFindingsSendNoQueryForATableWithoutSuchColumns(t *testing.T) {
	s, srv := columnsSnapshot(t, [][]driver.Value{
		{"a", "l", "varchar", "varchar(5)", "YES", "", "latin1"},
		{"a", "u", "varchar", "varchar(5)", "YES", "", "utf8mb4"},
		{"a", "n", "int", "int", "YES", "", nil},
		{"a", "g", "varchar", "varchar(5)", "YES", "STORED GENERATED", "cp932"},
		{"a", "v", "varchar", "varchar(5)", "YES", "VIRTUAL GENERATED", "sjis"},
	})
	got, err := s.unassignedFindings(context.Background(), []string{"a"}, InspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("%+v", got)
	}
	if !slices.Equal(srv.sent, []string{srv.columnsQuery}) {
		t.Errorf("only the catalog is read: %q", srv.sent)
	}
}

// The names are quoted in the query, so the guard passes whatever they hold.
func TestUnassignedQueryWithMarksInNamesPassesTheGuard(t *testing.T) {
	for _, tt := range []struct{ db, table, column string }{
		{"shop", "wait for update", "a;b"},
		{"shop", "sleep(1)", "a--b"},
		{"lock in share mode", "t#/*", "a`'\""},
	} {
		s := &Snapshot{name: tt.db}
		q := s.unassignedQuery(tt.table, []columnRow{{name: tt.column, charset: "cp932"}}, true)
		if err := checkReadOnlyStatement(q); err != nil {
			t.Error(err)
		}
	}
}

func TestRowFindingsWithNoScanSendNoQuery(t *testing.T) {
	s, srv := columnsSnapshot(t, [][]driver.Value{
		{"a", "v", "varchar", "varchar(5)", "YES", "", "cp932"},
	})
	got, err := s.rowFindings(context.Background(), []string{"a"}, InspectOptions{NoScan: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || len(srv.sent) != 0 {
		t.Errorf("findings %+v, sent %q", got, srv.sent)
	}
	if f := noScanFinding(InspectOptions{NoScan: true}); f.Severity != finding.Info || !strings.Contains(f.Message, "C17") {
		t.Errorf("the info of --no-scan must name C17: %+v", f)
	}
}

func TestUnassignedQueryCountsWithTheItemOfTheDump(t *testing.T) {
	s := &Snapshot{name: "shop"}
	cols := []columnRow{{name: "a", charset: "cp932"}, {name: "b", charset: "ujis"}}
	want := "SELECT COUNT(" + lostCheckSelect(unassignedColumn(cols[0])) + ")," +
		" COUNT(" + lostCheckSelect(unassignedColumn(cols[1])) + ") FROM `shop`.`t`"
	if got := s.unassignedQuery("t", cols, false); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if err := checkReadOnlyStatement(want); err != nil {
		t.Error(err)
	}
}

// The dump of --target mysql also stops on a lost value without its HEX, so
// those are counted after the lost values, in the same pass (B-278).
func TestUnassignedQueryCountsTheValuesWithoutHex(t *testing.T) {
	s := &Snapshot{name: "shop"}
	cols := []columnRow{{name: "a", charset: "cp932"}, {name: "b", charset: "ujis"}}
	var parts []string
	for _, c := range cols {
		parts = append(parts, "COUNT("+lostCheckSelect(unassignedColumn(c))+")")
	}
	for _, c := range cols {
		parts = append(parts, "COALESCE(SUM(("+lostCheckSelect(unassignedColumn(c))+") = '-'), 0)")
	}
	want := "SELECT " + strings.Join(parts, ", ") + " FROM `shop`.`t`"
	if got := s.unassignedQuery("t", cols, true); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if err := checkReadOnlyStatement(want); err != nil {
		t.Error(err)
	}
}

func TestUnassignedFindingIsAnErrorWhenTheDumpStops(t *testing.T) {
	col := columnRow{name: "v", charset: "cp932"}
	for _, target := range []string{"", TargetMySQL} {
		f := unassignedFinding("t", col, 3, 2, InspectOptions{Target: target})
		if f.Severity != finding.Error || len(f.Recommend) != 0 {
			t.Errorf("target %q: %+v", target, f)
		}
		for _, want := range []string{"3 value(s)", "stops on 2 of them", "max_allowed_packet"} {
			if !strings.Contains(f.Message, want) {
				t.Errorf("target %q: %q lacks %q", target, f.Message, want)
			}
		}
	}
}

func TestUnassignedFindingSeverityFollowsTargetAndFlag(t *testing.T) {
	col := columnRow{name: "v", charset: "cp932"}
	for _, tt := range []struct {
		target    string
		replace   bool
		sev       finding.Severity
		recommend []string
		text      string
	}{
		{"", false, finding.Info, nil, "keeping the original bytes"},
		{TargetMySQL, false, finding.Info, nil, "keeping the original bytes"},
		{TargetMySQL, true, finding.Info, nil, "keeping the original bytes"},
		{TargetSQLite, false, finding.Error, []string{"--target mysql", "--replace-unmappable"}, "--target sqlite stops"},
		{TargetPostgres, false, finding.Error, []string{"--target mysql", "--replace-unmappable"}, "--target postgres stops"},
		{TargetCockroachDB, false, finding.Error, []string{"--target mysql", "--replace-unmappable"}, "--target cockroachdb stops"},
		{TargetD1, false, finding.Error, []string{"--target mysql", "--replace-unmappable"}, "--target d1 stops"},
		{TargetSQLite, true, finding.Warn, nil, `written as "?"`},
		{TargetPostgres, true, finding.Warn, nil, `written as "?"`},
		{TargetCockroachDB, true, finding.Warn, nil, `written as "?"`},
		{TargetD1, true, finding.Warn, nil, `written as "?"`},
	} {
		f := unassignedFinding("t", col, 3, 0, InspectOptions{Target: tt.target, ReplaceUnmappable: tt.replace})
		if f.ID != "C17" || f.Severity != tt.sev || f.Scope != finding.Column || f.Object != "t.v" ||
			!slices.Equal(f.Recommend, tt.recommend) {
			t.Errorf("target %q, replace %v: %+v", tt.target, tt.replace, f)
		}
		for _, want := range []string{"3 value(s)", "`v`", "character set cp932", tt.text} {
			if !strings.Contains(f.Message, want) {
				t.Errorf("target %q, replace %v: %q lacks %q", tt.target, tt.replace, f.Message, want)
			}
		}
	}
	if f := unassignedFinding("t", col, 3, 0, InspectOptions{Target: TargetMySQL}); !strings.Contains(f.Message, "cockroachdb and d1") {
		t.Errorf("C17 info does not list d1: %q", f.Message)
	}
}
