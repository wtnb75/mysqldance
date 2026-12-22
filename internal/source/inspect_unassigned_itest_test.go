package source

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/finding"
)

// c17ByColumn returns the C17 results of a check of db, by "table.column".
func c17ByColumn(db string, fs []finding.Finding) map[string]finding.Finding {
	out := map[string]finding.Finding{}
	for _, f := range byID(fs, "C17") {
		out[strings.TrimPrefix(f.Object, db+".")] = f
	}
	return out
}

// TestInspectUnassignedCodesAreCounted checks the count of each column: NULL,
// a real "?", assigned codes and the empty string do not count, and two columns
// of one table count their own values.
func TestInspectUnassignedCodesAreCounted(t *testing.T) {
	cfg, db, conn := testDB(t)
	for _, c := range unassignedCases {
		mustExec(t, conn,
			fmt.Sprintf("CREATE TABLE t_%[1]s (id INT PRIMARY KEY, a VARCHAR(20) CHARACTER SET %[1]s,"+
				" b TEXT CHARACTER SET %[1]s) ENGINE=InnoDB", c.charset),
			fmt.Sprintf("INSERT INTO t_%[1]s VALUES"+
				" (1, _%[1]s X'%[2]s', _%[1]s X'%[3]s'),"+
				" (2, _%[1]s X'61%[2]s62', _%[1]s X'%[2]s'),"+
				" (3, _%[1]s X'%[2]s', _%[1]s X'3F'),"+
				" (4, _%[1]s X'%[3]s', NULL),"+
				" (5, _%[1]s X'3F', _%[1]s X''),"+
				" (6, NULL, NULL)", c.charset, c.unassigned, c.assigned),
		)
	}
	var sent []string
	fs, err := inspect(context.Background(), cfg, []string{db}, InspectOptions{Target: TargetSQLite},
		func(q string) { sent = append(sent, q) })
	if err != nil {
		t.Fatal(err)
	}
	got := c17ByColumn(db, fs)
	for _, c := range unassignedCases {
		for column, count := range map[string]string{"a": "3 value(s)", "b": "1 value(s)"} {
			obj := "t_" + c.charset + "." + column
			f, ok := got[obj]
			if !ok || f.Severity != finding.Error || !strings.Contains(f.Message, count) ||
				!strings.Contains(f.Message, "character set "+c.charset) {
				t.Errorf("%s: %+v, want %q", obj, f, count)
			}
		}
		scans := 0
		for _, q := range sent {
			if strings.Contains(q, "`"+db+"`.`t_"+c.charset+"`") && strings.Contains(q, "IS NOT NULL), 0)") {
				scans++
			}
		}
		if scans != 1 {
			t.Errorf("t_%s: %d scans, want 1", c.charset, scans)
		}
	}
	if len(got) != 2*len(unassignedCases) {
		t.Errorf("%+v", got)
	}
}

// TestInspectUnassignedCodesGiveNothingWhereThereIsNoProblem checks that a
// column without such a value, a latin1 or utf8mb4 column, a generated column
// and a view give no result.
func TestInspectUnassignedCodesGiveNothingWhereThereIsNoProblem(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE ok (id INT PRIMARY KEY, c VARCHAR(20) CHARACTER SET cp932,"+
			" l VARCHAR(20) CHARACTER SET latin1, u VARCHAR(20) CHARACTER SET utf8mb4) ENGINE=InnoDB",
		"INSERT INTO ok VALUES (1, _cp932 X'82A0', 0xE9, 'x'), (2, _cp932 X'3F', 0x3F, '?'), (3, NULL, NULL, NULL)",
		"CREATE VIEW v AS SELECT c FROM ok")
	if !isMySQLBefore57(t, conn) {
		mustExec(t, conn,
			"CREATE TABLE gen (id INT PRIMARY KEY, a VARCHAR(10) CHARACTER SET cp932,"+
				" g VARCHAR(20) CHARACTER SET cp932 AS (CONCAT(a, _cp932 X'8540')) STORED) ENGINE=InnoDB",
			"INSERT INTO gen (id, a) VALUES (1, 'a')")
	}
	fs, err := InspectWith(context.Background(), cfg, []string{db}, InspectOptions{Target: TargetPostgres})
	if err != nil {
		t.Fatal(err)
	}
	if got := c17ByColumn(db, fs); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// TestInspectUnassignedCodesWithASelectOnlyAccount runs the scan with SELECT
// only, checks every statement that was sent, and that --no-scan sends none of
// the scan.
func TestInspectUnassignedCodesWithASelectOnlyAccount(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET cp932) ENGINE=InnoDB",
		"INSERT INTO t VALUES (1, _cp932 X'8540')")
	acct := catalogAccount(t, cfg, db, conn, "SELECT ON {db}.*")
	for _, noScan := range []bool{false, true} {
		var sent []string
		fs, err := inspect(context.Background(), acct, []string{db}, InspectOptions{NoScan: noScan},
			func(q string) { sent = append(sent, q) })
		if err != nil {
			t.Fatal(err)
		}
		scans := 0
		for _, q := range sent {
			if err := checkReadOnlyStatement(q); err != nil {
				t.Errorf("%v", err)
			}
			if strings.Contains(q, "`"+db+"`.`t`") && strings.Contains(q, "IS NOT NULL), 0)") {
				scans++
			}
		}
		want := 1
		if noScan {
			want = 0
		}
		if scans != want || len(c17ByColumn(db, fs)) != want {
			t.Errorf("no-scan %v: %d scans, %+v", noScan, scans, c17ByColumn(db, fs))
		}
	}
}

// TestInspectUnassignedCodesReportAColumnNameItCannotSend checks that a column
// whose name the read-only guard refuses is reported, and does not stop the
// check.
func TestInspectUnassignedCodesReportAColumnNameItCannotSend(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE h (id INT PRIMARY KEY, `a--b` VARCHAR(10) CHARACTER SET cp932,"+
			" s VARCHAR(10) CHARACTER SET cp932) ENGINE=InnoDB",
		"INSERT INTO h VALUES (1, _cp932 X'8540', _cp932 X'8540')")
	fs, err := InspectWith(context.Background(), cfg, []string{db}, InspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := c17ByColumn(db, fs)
	if f := got["h.a--b"]; f.Severity != finding.Unknown || !strings.Contains(f.Message, "not read") {
		t.Errorf("h.a--b: %+v", f)
	}
	if f := got["h.s"]; f.Severity != finding.Info || !strings.Contains(f.Message, "1 value(s)") {
		t.Errorf("h.s: %+v", f)
	}
}

// TestInspectUnassignedCodesReportATableNameItCannotSend checks that a table
// whose name the read-only guard refuses in a SELECT is reported, and that the
// check goes on with the other tables.
func TestInspectUnassignedCodesReportATableNameItCannotSend(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE `wait for update` (id INT PRIMARY KEY, v VARCHAR(10) CHARACTER SET cp932) ENGINE=InnoDB",
		"INSERT INTO `wait for update` VALUES (1, _cp932 X'8540')",
		"CREATE TABLE z (id INT PRIMARY KEY, v VARCHAR(10) CHARACTER SET cp932) ENGINE=InnoDB",
		"INSERT INTO z VALUES (1, _cp932 X'8540')")
	fs, err := InspectWith(context.Background(), cfg, []string{db}, InspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := c17ByColumn(db, fs)
	if f := got["wait for update.v"]; f.Severity != finding.Unknown || !strings.Contains(f.Message, "not read") {
		t.Errorf("wait for update.v: %+v", f)
	}
	if f := got["z.v"]; f.Severity != finding.Info || !strings.Contains(f.Message, "1 value(s)") {
		t.Errorf("z.v: %+v", f)
	}
}
