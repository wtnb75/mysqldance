package source

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// comZeroNames are the counters of the statements that write, lock, change the
// privileges or flush. Every server tested must have each of them.
var comZeroNames = []string{
	"Com_flush", "Com_lock_tables", "Com_unlock_tables",
	"Com_insert", "Com_insert_select", "Com_update", "Com_update_multi",
	"Com_delete", "Com_delete_multi", "Com_replace", "Com_replace_select",
	"Com_load", "Com_truncate", "Com_rename_table",
	"Com_grant", "Com_revoke", "Com_revoke_all",
	"Com_optimize", "Com_repair", "Com_analyze",
}

// comZeroPrefixes are the families whose members differ between servers: each
// counter the server has under them must be 0.
var comZeroPrefixes = []string{"Com_create_", "Com_drop_", "Com_alter_"}

// comCounters reads the Com_* counters of the session of conn.
func comCounters(ctx context.Context, conn *sql.Conn) (map[string]uint64, error) {
	rows, err := conn.QueryContext(ctx, "SHOW SESSION STATUS LIKE 'Com_%'")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]uint64{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		// "_" is a wildcard of LIKE: Compression and others match too.
		if !strings.HasPrefix(name, "Com_") {
			continue
		}
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, rows.Err()
}

// checkComCounters fails the test for a counter of a statement that check must
// not send. Com_select shows that the counters are those of the session that
// did the work.
func checkComCounters(t *testing.T, counters map[string]uint64) {
	t.Helper()
	if counters["Com_select"] == 0 {
		t.Errorf("Com_select is 0: the counters are not those of a session that read")
	}
	for _, name := range comZeroNames {
		if n, ok := counters[name]; !ok {
			t.Errorf("the server has no %s", name)
		} else if n != 0 {
			t.Errorf("%s = %d, want 0", name, n)
		}
	}
	for _, prefix := range comZeroPrefixes {
		var found int
		for name, n := range counters {
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			found++
			if n != 0 {
				t.Errorf("%s = %d, want 0", name, n)
			}
		}
		if found == 0 {
			t.Errorf("the server has no %s* counter", prefix)
		}
	}
}

// comFixture makes a database with a MyISAM table, an InnoDB table, a view and
// the other objects that check reads.
func comFixture(t *testing.T) (Config, string) {
	t.Helper()
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE m (a int PRIMARY KEY, d date) ENGINE=MyISAM",
		"INSERT INTO m VALUES (1, '2026-01-02')",
		"CREATE TABLE i (a int PRIMARY KEY, s varchar(10)) ENGINE=InnoDB",
		"INSERT INTO i VALUES (1, 'x')",
		"CREATE VIEW vw AS SELECT a FROM i",
		"CREATE TRIGGER tr BEFORE INSERT ON i FOR EACH ROW SET NEW.s = NEW.s",
		"CREATE PROCEDURE p() SELECT 1",
		"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DISABLE DO SELECT 1")
	return cfg, db
}

// TestInspectComCountersStayZero asks the server, at the end of check, how often
// the session ran a statement that writes, locks, changes the privileges or
// flushes (design document, section 13.6, item 4). It catches a statement that
// the record of what was sent would miss.
func TestInspectComCountersStayZero(t *testing.T) {
	cfg, db := comFixture(t)
	var counters map[string]uint64
	var reads int
	// TargetPostgres makes check read the rows too.
	opt := InspectOptions{Target: TargetPostgres, atEnd: func(ctx context.Context, conn *sql.Conn) {
		reads++
		var err error
		if counters, err = comCounters(ctx, conn); err != nil {
			t.Error(err)
		}
	}}
	if _, err := inspect(context.Background(), cfg, []string{db}, opt, nil); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("the counters were read %d times, want once", reads)
	}
	checkComCounters(t, counters)
}

// TestInspectComCountersStayZeroInCheckSnapshot is the same for the second
// session of check, the one of C11, after the reads that C11 makes in it
// (checkrun.conversion.database).
func TestInspectComCountersStayZeroInCheckSnapshot(t *testing.T) {
	cfg, db := comFixture(t)
	ctx := context.Background()
	s, done, err := OpenCheckSnapshot(ctx, cfg, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	tables, _, err := s.Tables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := s.Defs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Views(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Triggers(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Routines(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Events(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if d, ok := defs[table.Name]; ok {
			table.Def = &d
		}
		if err := s.ScanRows(ctx, table, func([]sqlvalue.Value) error { return nil }); err != nil {
			t.Fatalf("%s: %v", table.Name, err)
		}
	}
	counters, err := comCounters(ctx, s.conn)
	if err != nil {
		t.Fatal(err)
	}
	checkComCounters(t, counters)
}
