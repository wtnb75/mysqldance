package source

import (
	"context"
	"slices"
	"testing"

	"mysqldance/internal/finding"
)

// TestInspectLargeTableAndCharsets is C13 and C16 on a real server, and that
// their queries are reads.
func TestInspectLargeTableAndCharsets(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE nokey (a int, s varchar(10) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin) ENGINE=InnoDB",
		"CREATE TABLE keyed (id int PRIMARY KEY, s varchar(10) CHARACTER SET latin1 COLLATE latin1_swedish_ci) ENGINE=InnoDB",
		"INSERT INTO nokey VALUES (1, 'x'), (2, 'y')",
		"INSERT INTO keyed VALUES (1, 'x'), (2, 'y')")

	var sent []string
	run := func(threshold int64) []finding.Finding {
		t.Helper()
		c := cfg
		c.LargeTableRows = threshold
		fs, err := inspect(context.Background(), c, []string{db}, InspectOptions{NoScan: true}, func(q string) { sent = append(sent, q) })
		if err != nil {
			t.Fatal(err)
		}
		return fs
	}
	// A negative threshold, so that the result does not depend on TABLE_ROWS.
	fs := run(-1)
	c13 := byID(fs, "C13")
	if len(c13) != 1 || c13[0].Object != db+".nokey" || c13[0].Severity != finding.Warn {
		t.Errorf("C13 must be one warn for the table without a key: %+v", c13)
	}
	c16 := byID(fs, "C16")
	want := "character sets of the columns: latin1, utf8mb4; collations: latin1_swedish_ci, utf8mb4_bin"
	if len(c16) != 1 || c16[0].Object != db || c16[0].Severity != finding.Info || c16[0].Message != want {
		t.Errorf("C16 = %+v, want %q", c16, want)
	}
	if c08 := byID(fs, "C08"); len(c08) != 0 {
		t.Errorf("C08 is not output: %+v", c08)
	}
	if got := byID(run(0), "C13"); len(got) != 0 {
		t.Errorf("small tables are under the default threshold: %+v", got)
	}
	for _, q := range sent {
		if err := checkReadOnlyStatement(q); err != nil {
			t.Errorf("sent a statement that is not allowed: %v", err)
		}
	}
	if !slices.Contains(sent, "SELECT @@lower_case_table_names") {
		t.Error("lower_case_table_names was not read")
	}
}

// TestInspectTableNamesThatDifferOnlyInCase is C10 on a real server: an error
// where the server keeps both names and the dump cannot write both files.
func TestInspectTableNamesThatDifferOnlyInCase(t *testing.T) {
	cfg, db, conn := testDB(t)
	lctn, err := lowerCaseTableNames(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if lctn != 0 {
		t.Skip("the server does not keep two names that differ only in case")
	}
	mustExec(t, conn, "CREATE TABLE T1 (id int PRIMARY KEY)", "CREATE TABLE t1 (id int PRIMARY KEY)")

	fs, err := Inspect(context.Background(), cfg, []string{db})
	if err != nil {
		t.Fatal(err)
	}
	c10 := byID(fs, "C10")
	if len(c10) != 1 || c10[0].Object != db+".t1" || c10[0].Severity != finding.Error {
		t.Errorf("C10 = %+v", c10)
	}

	// The dump with --case-safe-names writes both files.
	fs, err = InspectWith(context.Background(), cfg, []string{db}, InspectOptions{CaseSafeNames: true})
	if err != nil {
		t.Fatal(err)
	}
	if c10 := byID(fs, "C10"); len(c10) != 0 {
		t.Errorf("C10 with CaseSafeNames = %+v", c10)
	}
}
