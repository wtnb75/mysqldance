package source

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// zeroDateFixture creates the table of the C09 tests: each of the columns d (DATE),
// dt (DATETIME) and ts (TIMESTAMP) holds a zero date, a zero month, a zero day
// and a good date, and a table with no date column. The test connection works
// with sql_mode = ” so that the zero dates are accepted.
func zeroDateFixture(t *testing.T, conn *sql.Conn) {
	t.Helper()
	mustExec(t, conn,
		"SET SESSION sql_mode = ''",
		"CREATE TABLE z (id int PRIMARY KEY, d DATE NULL, dt DATETIME NULL, ts TIMESTAMP NULL DEFAULT NULL) ENGINE=InnoDB",
		"INSERT INTO z VALUES (1, '0000-00-00', '0000-00-00 00:00:00', '0000-00-00 00:00:00')",
		"INSERT INTO z VALUES (2, '2020-00-10', '2020-00-10 01:02:03', NULL)",
		"INSERT INTO z VALUES (3, '2020-01-00', '2020-01-00 04:05:06', NULL)",
		"INSERT INTO z VALUES (4, '2020-01-10', '2020-01-10 07:08:09', '2020-01-10 07:08:09')",
		"INSERT INTO z VALUES (5, NULL, NULL, NULL)",
		"CREATE TABLE plain (id int PRIMARY KEY, s varchar(10)) ENGINE=InnoDB")
}

// c09Values returns the C09 results of the rows, by object.
func c09Values(fs []finding.Finding) map[string]finding.Finding {
	out := map[string]finding.Finding{}
	for _, f := range byID(fs, "C09") {
		if f.Scope == finding.Column && strings.Contains(f.Message, "zero or partial date") {
			out[f.Object] = f
		}
	}
	return out
}

// TestInspectZeroDatesAreCountedPerColumn checks the count of each column and the
// severity for each --target.
func TestInspectZeroDatesAreCountedPerColumn(t *testing.T) {
	cfg, db, conn := testDB(t)
	zeroDateFixture(t, conn)
	for _, tt := range []struct {
		target string
		want   finding.Severity
	}{
		{TargetMySQL, finding.Info},
		{TargetSQLite, finding.Info},
		{TargetD1, finding.Info},
		{TargetPostgres, finding.Error},
		{TargetCockroachDB, finding.Error},
	} {
		t.Run(tt.target, func(t *testing.T) {
			fs, err := InspectWith(context.Background(), cfg, []string{db}, InspectOptions{Target: tt.target})
			if err != nil {
				t.Fatal(err)
			}
			got := c09Values(fs)
			for obj, n := range map[string]string{db + ".z.d": "3 value(s)", db + ".z.dt": "3 value(s)", db + ".z.ts": "1 value(s)"} {
				f, ok := got[obj]
				if !ok || f.Severity != tt.want || !strings.Contains(f.Message, n) {
					t.Errorf("%s: %+v (want %s of severity %s)", obj, f, n, tt.want)
				}
			}
			if len(got) != 3 {
				t.Errorf("only the three columns have a result: %+v", got)
			}
		})
	}
}

// TestInspectZeroDatesAreTheValuesThePostgresDumpRefuses checks that C09 counts
// the values that PostgresLiteral (the dump of --target postgres) refuses, no
// more and no fewer.
func TestInspectZeroDatesAreTheValuesThePostgresDumpRefuses(t *testing.T) {
	cfg, db, conn := testDB(t)
	zeroDateFixture(t, conn)
	fs, err := InspectWith(context.Background(), cfg, []string{db}, InspectOptions{Target: TargetPostgres})
	if err != nil {
		t.Fatal(err)
	}
	got := c09Values(fs)

	for col, kind := range map[string]sqlvalue.PGKind{"d": sqlvalue.PGDate, "dt": sqlvalue.PGTimestamp, "ts": sqlvalue.PGTimestamp} {
		rows, err := conn.QueryContext(context.Background(), "SELECT `"+col+"` FROM z")
		if err != nil {
			t.Fatal(err)
		}
		refused := 0
		for rows.Next() {
			var v sql.RawBytes
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			if v == nil {
				continue
			}
			if _, err := sqlvalue.PostgresLiteral(sqlvalue.PGColumn{Kind: kind}, v, false); err != nil {
				refused++
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		if refused == 0 {
			t.Fatalf("the fixture must hold a value that the dump refuses in %s", col)
		}
		if f := got[db+".z."+col]; !strings.Contains(f.Message, fmt.Sprintf("%d value(s)", refused)) {
			t.Errorf("column %s: the dump refuses %d value(s), check says %+v", col, refused, f)
		}
	}
}

// TestInspectZeroDefaultIsReadFromTheCatalog checks the DEFAULT '0000-00-00 ...'
// of a column, found also with --no-scan.
func TestInspectZeroDefaultIsReadFromTheCatalog(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "SET SESSION sql_mode = ''",
		"CREATE TABLE dflt (id int PRIMARY KEY, made DATETIME NOT NULL DEFAULT '0000-00-00 00:00:00', ok DATETIME NULL DEFAULT NULL) ENGINE=InnoDB")
	for _, tt := range []struct {
		target string
		noScan bool
		want   finding.Severity
	}{
		{TargetMySQL, false, finding.Info},
		{TargetSQLite, false, finding.Info},
		{TargetD1, false, finding.Info},
		{TargetPostgres, false, finding.Warn},
		{TargetPostgres, true, finding.Warn},
	} {
		fs, err := InspectWith(context.Background(), cfg, []string{db}, InspectOptions{Target: tt.target, NoScan: tt.noScan})
		if err != nil {
			t.Fatal(err)
		}
		var got []finding.Finding
		for _, f := range byID(fs, "C09") {
			if strings.Contains(f.Message, "DEFAULT") && f.Scope == finding.Column {
				got = append(got, f)
			}
		}
		if len(got) != 1 || got[0].Object != db+".dflt.made" || got[0].Severity != tt.want {
			t.Errorf("target %s, no-scan %v: %+v", tt.target, tt.noScan, got)
		}
	}
}

// TestInspectNoScanSendsNoQueryOnTheRows checks that --no-scan reads no row of
// the tables, says so in one info, and still checks the structure.
func TestInspectNoScanSendsNoQueryOnTheRows(t *testing.T) {
	cfg, db, conn := testDB(t)
	zeroDateFixture(t, conn)
	run := func(noScan bool) ([]finding.Finding, []string) {
		var sent []string
		fs, err := inspect(context.Background(), cfg, []string{db}, InspectOptions{Target: TargetPostgres, NoScan: noScan},
			func(q string) { sent = append(sent, q) })
		if err != nil {
			t.Fatal(err)
		}
		return fs, sent
	}
	onTable := func(sent []string) (n int) {
		for _, q := range sent {
			if strings.Contains(q, "`"+db+"`.`z`") && strings.HasPrefix(strings.ToUpper(q), "SELECT") {
				n++
			}
		}
		return n
	}

	fs, sent := run(false)
	if onTable(sent) != 1 || len(c09Values(fs)) != 3 {
		t.Errorf("a scan reads the table once: %d queries, %+v", onTable(sent), c09Values(fs))
	}
	for _, f := range byID(fs, "C09") {
		if strings.Contains(f.Message, "--no-scan") {
			t.Errorf("no --no-scan info without --no-scan: %+v", f)
		}
	}

	fs, sent = run(true)
	if onTable(sent) != 0 {
		t.Errorf("--no-scan sent a query on the rows: %q", sent)
	}
	var notes []finding.Finding
	for _, f := range byID(fs, "C09") {
		if strings.Contains(f.Message, "--no-scan") {
			notes = append(notes, f)
		}
	}
	if len(notes) != 1 || notes[0].Severity != finding.Info || notes[0].Scope != finding.Server || len(c09Values(fs)) != 0 {
		t.Errorf("one info and no count: %+v, %+v", notes, c09Values(fs))
	}
	for _, q := range sent {
		if err := checkReadOnlyStatement(q); err != nil {
			t.Errorf("%v", err)
		}
	}
}

// TestInspectZeroDateSettingsAreReadFromTheServer checks that the settings are
// read without an error on every server, and that a finding says what it is.
func TestInspectZeroDateSettingsAreReadFromTheServer(t *testing.T) {
	_, _, conn := testDB(t)
	f, found, err := zeroDateSettings(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: finding %v: %+v", serverVersion(t, conn), found, f)
	// MySQL 5.6 has explicit_defaults_for_timestamp off and no NO_ZERO_DATE by
	// default; 5.5 has no such variable. 5.7 has it off, but its default sql_mode
	// holds NO_ZERO_DATE, so it gives no finding either; 8.0 and later start with
	// it on.
	if isMySQL56(t, conn) && !found {
		t.Error("MySQL 5.6 with its defaults must give the finding")
	}
	if isMySQL55(t, conn) && found {
		t.Errorf("MySQL 5.5 has no explicit_defaults_for_timestamp: %+v", f)
	}
	if found && (f.ID != "C09" || f.Severity != finding.Info) {
		t.Errorf("%+v", f)
	}
}

// TestInspectZeroDatesWithAReadOnlyAccount runs the scan with SELECT only.
func TestInspectZeroDatesWithAReadOnlyAccount(t *testing.T) {
	cfg, db, conn := testDB(t)
	zeroDateFixture(t, conn)
	acct := catalogAccount(t, cfg, db, conn, "SELECT, TRIGGER ON {db}.*")
	fs, err := InspectWith(context.Background(), acct, []string{db}, InspectOptions{Target: TargetPostgres})
	if err != nil {
		t.Fatal(err)
	}
	if got := c09Values(fs); len(got) != 3 {
		t.Errorf("%+v", got)
	}
}
