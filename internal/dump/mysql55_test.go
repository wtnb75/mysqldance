package dump

import (
	"strings"
	"testing"

	"mysqldance/internal/naming"
)

// isMySQL55 reports whether the test server is MySQL 5.5. Tests use it only to
// leave out what 5.5 lacks; production code never asks.
func (e *env) isMySQL55(t *testing.T) bool {
	t.Helper()
	return strings.HasPrefix(e.serverVersion(t), "5.5.")
}

// TestMySQL55RoundTrip dumps a 5.5 database that has what 5.5 writes
// differently (int(11), zero dates, implicit TIMESTAMP defaults, MyISAM) and
// Japanese text, restores it into 5.5 and compares every row and value, then
// restores the same files into the second server (MySQL 8.4 or MariaDB, named
// by MYSQLDANCE_TEST_RESTORE_DSN) and compares again.
func TestMySQL55RoundTrip(t *testing.T) {
	e := newEnv(t)
	if !e.isMySQL55(t) {
		t.Skip("MySQL 5.5 only")
	}
	db := uniqueName(t)
	// A latin1 database, as the official image makes when it is not told otherwise.
	e.createDBWith(t, db, " CHARACTER SET latin1")
	e.exec(t,
		// A session setting of the admin connection, so the fixture does not depend
		// on the server's configuration; the dump reads with its own session.
		"SET SESSION sql_mode = ''",
		"CREATE TABLE md ("+
			" id INT NOT NULL PRIMARY KEY,"+
			" a VARCHAR(20) DEFAULT NULL,"+
			" b VARCHAR(40) NOT NULL DEFAULT 'it''s \\\\ ok',"+
			" u VARCHAR(40) CHARACTER SET utf8mb4 NULL,"+
			" bits BIT(5) NULL,"+
			" bl BLOB NULL,"+
			" dec_ DECIMAL(10,2) NULL,"+
			" f FLOAT NULL,"+
			" yr YEAR NULL,"+
			" dt DATETIME NULL,"+
			" zd DATE NULL,"+
			" zdt DATETIME NULL,"+
			" KEY ka (a(5)))",
		"INSERT INTO md (id, a, b, u, bits, bl, dec_, f, yr, dt, zd, zdt) VALUES"+
			" (1, 'x', 'line1\\nline2 \"q\"', '日本語 😀', b'10101', 0x00FF10, 1.50, 0.1, 2024,"+
			" '2024-01-02 03:04:05', '0000-00-00', '2020-00-10 00:00:00'),"+
			" (2, NULL, DEFAULT, NULL, NULL, '', NULL, NULL, NULL, NULL, NULL, '0000-00-00 00:00:00')",
		// 5.5 gives the first TIMESTAMP NOT NULL a CURRENT_TIMESTAMP default and
		// the second DEFAULT '0000-00-00 00:00:00' by itself.
		"CREATE TABLE z (id INT NOT NULL PRIMARY KEY, a TIMESTAMP NOT NULL, b TIMESTAMP NOT NULL)",
		"INSERT INTO z (id, a) VALUES (1, '2024-01-02 03:04:05'), (2, '2024-06-07 08:09:10')",
	)
	e.exec(t, legacyObjects...)

	dir := t.TempDir()
	e.dump(t, dir, db)
	schema := readFiles(t, dir)[naming.SchemaFile(db)]
	// The server's form is kept, not converted, with the defaults the server
	// gave the TIMESTAMP columns of z by itself.
	for _, want := range []string{
		"`id` int(11) NOT NULL", "DEFAULT CHARSET=latin1",
		"`a` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP",
		"`b` timestamp NOT NULL DEFAULT '0000-00-00 00:00:00'",
	} {
		if !strings.Contains(schema, want) {
			t.Errorf("the schema lacks %q:\n%s", want, schema)
		}
	}

	before := e.contents(t, db)
	if got := before["VIEW m_mid"]; len(got) != 2 {
		t.Fatalf("m_mid rows = %q, want 2 rows", got)
	}
	// The comparisons below must see the zero dates and the Japanese text, not a
	// NULL, an empty string or question marks.
	md := strings.Join(before["BASE TABLE md"], "\n")
	for _, want := range []string{`"0000-00-00"`, `"2020-00-10 00:00:00"`, `"0000-00-00 00:00:00"`, "日本語 😀"} {
		if !strings.Contains(md, want) {
			t.Fatalf("md has no %s; the test checks nothing: %q", want, before["BASE TABLE md"])
		}
	}
	for _, row := range before["BASE TABLE z"] {
		if !strings.Contains(row, "0000-00-00 00:00:00") {
			t.Fatalf("a row of z has no zero date in b: %q", row)
		}
	}
	e.roundTrip(t, dir, db)

	compareOnRestoreServer(t, dir, db, before)
}
