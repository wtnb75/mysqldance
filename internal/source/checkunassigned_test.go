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

func TestUnassignedFindingsReportATableOrDatabaseNameItCannotSend(t *testing.T) {
	for _, tt := range []struct{ db, table string }{
		{"shop", "wait for update"},
		{"shop", "sleep(1)"},
		{"lock in share mode", "t"},
	} {
		s, srv := columnsSnapshot(t, [][]driver.Value{
			{tt.table, "a", "varchar", "varchar(5)", "YES", "", "cp932"},
			{tt.table, "b", "varchar", "varchar(5)", "YES", "", "sjis"},
		})
		s.name = tt.db
		got, err := s.unassignedFindings(context.Background(), []string{tt.table}, InspectOptions{})
		if err != nil {
			t.Fatalf("%q.%q: %v", tt.db, tt.table, err)
		}
		if len(got) != 2 {
			t.Fatalf("%q.%q: %+v", tt.db, tt.table, got)
		}
		for i, column := range []string{"a", "b"} {
			f := got[i]
			if f.ID != "C17" || f.Severity != finding.Unknown || f.Object != tt.table+"."+column ||
				!strings.Contains(f.Message, "not read") || !strings.Contains(f.Message, "table or database") {
				t.Errorf("%q.%q: %+v", tt.db, tt.table, f)
			}
		}
		if !slices.Equal(srv.sent, []string{srv.columnsQuery}) {
			t.Errorf("%q.%q: only the catalog is read: %q", tt.db, tt.table, srv.sent)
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
	want := "SELECT COALESCE(SUM((" + rawCheckSelect(unassignedColumn(cols[0])) + ") IS NOT NULL), 0)," +
		" COALESCE(SUM((" + rawCheckSelect(unassignedColumn(cols[1])) + ") IS NOT NULL), 0) FROM `shop`.`t`"
	if got := s.unassignedQuery("t", cols); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if err := checkReadOnlyStatement(want); err != nil {
		t.Error(err)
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
		{TargetSQLite, true, finding.Warn, nil, `written as "?"`},
		{TargetPostgres, true, finding.Warn, nil, `written as "?"`},
	} {
		f := unassignedFinding("t", col, 3, InspectOptions{Target: tt.target, ReplaceUnmappable: tt.replace})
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
}
