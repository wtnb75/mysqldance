package source

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/finding"
)

// c12 returns the C12 results of a check of db, by "table.column".
func c12(t *testing.T, cfg Config, db string, opt InspectOptions) map[string]finding.Finding {
	t.Helper()
	fs, err := InspectWith(context.Background(), cfg, []string{db}, opt)
	if err != nil {
		t.Fatal(err)
	}
	return c12ByColumn(db, fs)
}

func c12ByColumn(db string, fs []finding.Finding) map[string]finding.Finding {
	out := map[string]finding.Finding{}
	for _, f := range byID(fs, "C12") {
		out[strings.TrimPrefix(f.Object, db+".")] = f
	}
	return out
}

// latin1Fixture creates a table of each class. t142 holds the values of design
// 14.2: in s, 3 are valid UTF-8 and 3 are not. The bytes are hex literals, which
// go into a latin1 column as they are.
func latin1Fixture(t *testing.T, conn *sql.Conn) {
	t.Helper()
	const latin1 = " varchar(50) CHARACTER SET latin1"
	mustExec(t, conn,
		"CREATE TABLE t142 (id int PRIMARY KEY, s"+latin1+" NULL) ENGINE=InnoDB",
		"INSERT INTO t142 VALUES (1, 0x68656C6C6F), (2, 0xE38182E38184E38186), (3, 0xC3A9), (4, 0xE9),"+
			" (5, 0xF09F9880), (6, 0x61E38182E9), (7, 0x8093), (8, NULL)",
		"CREATE TABLE allvalid (id int PRIMARY KEY, s text CHARACTER SET latin1) ENGINE=InnoDB",
		"INSERT INTO allvalid VALUES (9, 0xC3A9), (3, 0xC3A9), (7, 0xC3A9), (1, 0xC3A9), (4, 'ascii'),"+
			" (5, 0xC3A9), (2, 0xC3A9), (8, 0xC3A9)",
		// The first rows by the key are valid: the examples are the invalid ones.
		"CREATE TABLE mixed (id int PRIMARY KEY, s"+latin1+") ENGINE=InnoDB",
		"INSERT INTO mixed VALUES (10, 0xE9), (9, 0xE9), (1, 0xC3A9), (8, 0xE9), (7, 0xE9), (2, 0xC3A9), (6, 0xE9), (5, 0xE9)",
		"CREATE TABLE invalid (id int PRIMARY KEY, s"+latin1+") ENGINE=InnoDB",
		"INSERT INTO invalid VALUES (1, 0xE9), (2, 0x41E9)",
		// Each column counts its own values only, not those of the rows of the other.
		"CREATE TABLE two (id int PRIMARY KEY, a"+latin1+", b"+latin1+") ENGINE=InnoDB",
		"INSERT INTO two VALUES (1, 0xC3A9, 'ascii'), (2, NULL, 0xE9), (3, 'x', NULL)",
		"CREATE TABLE pair (u varchar(10) CHARACTER SET utf8mb4, n int, e enum('x','y') CHARACTER SET latin1, s"+latin1+","+
			" PRIMARY KEY (u, n)) ENGINE=InnoDB",
		"INSERT INTO pair VALUES ('b', 1, 'x', 0xC3A9), ('a', 2, 'y', 0xC3A9)",
	)
}

// TestInspectLatin1ClassifiesTheColumns checks the classes, the counts, the
// severities and the examples, and that two runs give the same results.
func TestInspectLatin1ClassifiesTheColumns(t *testing.T) {
	cfg, db, conn := testDB(t)
	latin1Fixture(t, conn)
	got := c12(t, cfg, db, InspectOptions{Target: TargetSQLite})

	for obj, want := range map[string]struct {
		sev      finding.Severity
		count    string
		examples string
	}{
		"t142.s":     {finding.Warn, "3 value(s) with non-ASCII bytes are valid UTF-8 and 3 are not", "key `id`=4; key `id`=6; key `id`=7"},
		"allvalid.s": {finding.Warn, "7 value(s)", "key `id`=1; key `id`=2; key `id`=3; key `id`=5; key `id`=7"},
		"mixed.s":    {finding.Warn, "2 value(s) with non-ASCII bytes are valid UTF-8 and 6 are not", "key `id`=5; key `id`=6; key `id`=7; key `id`=8; key `id`=9"},
		"invalid.s":  {finding.Info, "2 value(s)", ""},
		"two.a":      {finding.Warn, "has 1 value(s) with non-ASCII bytes, all valid UTF-8", "key `id`=1"},
		"two.b":      {finding.Info, "has 1 value(s) with non-ASCII bytes, none valid UTF-8", ""},
		"pair.s":     {finding.Warn, "2 value(s)", "key `u`='a', `n`=2; key `u`='b', `n`=1"},
	} {
		f, ok := got[obj]
		if !ok || f.Severity != want.sev || f.Scope != finding.Column || !strings.Contains(f.Message, want.count) {
			t.Errorf("%s: %+v (want %s, %q)", obj, f, want.sev, want.count)
			continue
		}
		_, examples, found := strings.Cut(f.Message, "; examples: ")
		if examples != want.examples || found != (want.examples != "") {
			t.Errorf("%s: examples %q, want %q", obj, examples, want.examples)
		}
	}
	if len(got) != 7 {
		t.Errorf("want 7 results, got %+v", got)
	}
	if again := c12(t, cfg, db, InspectOptions{Target: TargetSQLite}); !reflect.DeepEqual(got, again) {
		t.Errorf("two runs differ:\n%+v\n%+v", got, again)
	}
}

// TestInspectLatin1SeesEveryNonASCIIByte checks the condition that selects the
// rows: every byte from 0x80 to 0xFF is non-ASCII on every server.
func TestInspectLatin1SeesEveryNonASCIIByte(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE b (id int PRIMARY KEY, v varchar(5) CHARACTER SET latin1,"+
		" w char(5) CHARACTER SET latin1 COLLATE latin1_bin) ENGINE=InnoDB")
	for b := 0x80; b <= 0xFF; b++ {
		mustExec(t, conn, fmt.Sprintf("INSERT INTO b VALUES (%d, 0x%02X, 0x41%02X)", b, b, b))
	}
	got := c12(t, cfg, db, InspectOptions{})
	for _, obj := range []string{"b.v", "b.w"} {
		if f := got[obj]; f.Severity != finding.Info || !strings.Contains(f.Message, "128 value(s)") {
			t.Errorf("%s: %+v", obj, f)
		}
	}
}

// TestInspectLatin1SkipsWhatTheFlagCannotName checks that ASCII, NULL,
// generated columns, views and columns that are not latin1 give no result.
func TestInspectLatin1SkipsWhatTheFlagCannotName(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE plain (id int PRIMARY KEY, a varchar(20) CHARACTER SET latin1 NULL,"+
			" n varchar(20) CHARACTER SET latin1 NULL, u varchar(20) CHARACTER SET utf8mb4, b varbinary(10)) ENGINE=InnoDB",
		"INSERT INTO plain VALUES (1, 'ascii', NULL, CAST(0xC3A9 AS CHAR CHARACTER SET utf8mb4), 0xC3A9)")
	if !isMySQLBefore57(t, conn) {
		// The stored values of the generated column are not ASCII.
		mustExec(t, conn,
			"CREATE TABLE gen (id int PRIMARY KEY, a varchar(20) CHARACTER SET latin1,"+
				" g varchar(30) CHARACTER SET latin1 AS (CONCAT(a, _latin1 0xC3A9)) STORED) ENGINE=InnoDB",
			"INSERT INTO gen (id, a) VALUES (1, 'ascii')")
	}
	mustExec(t, conn,
		"CREATE TABLE src (id int PRIMARY KEY, s varchar(20) CHARACTER SET latin1) ENGINE=InnoDB",
		"CREATE VIEW v AS SELECT s FROM src",
		"INSERT INTO src VALUES (1, 0xC3A9)")
	got := c12(t, cfg, db, InspectOptions{})
	if len(got) != 1 || got["src.s"].Severity != finding.Warn {
		t.Errorf("only the base column has a result: %+v", got)
	}
}

// TestInspectLatin1ShowsNoKeyWhereItMustNot checks the tables whose key is not
// shown: without a key, with a latin1 column in the key, and with a mask tag.
func TestInspectLatin1ShowsNoKeyWhereItMustNot(t *testing.T) {
	cfg, db, conn := testDB(t)
	const latin1 = " varchar(20) CHARACTER SET latin1"
	mustExec(t, conn,
		"CREATE TABLE nokey (s"+latin1+") ENGINE=InnoDB",
		"INSERT INTO nokey VALUES (0xC3A9), (0xC3A9)",
		"CREATE TABLE latinkey (k"+latin1+" NOT NULL, s"+latin1+", PRIMARY KEY (k)) ENGINE=InnoDB",
		"INSERT INTO latinkey VALUES (0xC3A9, 0xC3A9)",
		"CREATE TABLE maskkey (id int PRIMARY KEY COMMENT '@mask:nullify', s"+latin1+") ENGINE=InnoDB",
		"INSERT INTO maskkey VALUES (1, 0xC3A9)",
		"CREATE TABLE maskcol (id int PRIMARY KEY, s"+latin1+" COMMENT '@mask:nullify') ENGINE=InnoDB",
		"INSERT INTO maskcol VALUES (1, 0xE9), (2, 0xC3A9)")
	got := c12(t, cfg, db, InspectOptions{})
	for obj, count := range map[string]string{
		"nokey.s": "2 value(s)", "latinkey.k": "1 value(s)", "latinkey.s": "1 value(s)",
		"maskkey.s": "1 value(s)", "maskcol.s": "1 value(s) with non-ASCII bytes are valid UTF-8 and 1 are not",
	} {
		f := got[obj]
		if !strings.Contains(f.Message, count) || strings.Contains(f.Message, "example") || strings.Contains(f.Message, "key `") {
			t.Errorf("%s: %+v", obj, f)
		}
	}
	if len(got) != 5 {
		t.Errorf("want 5 results: %+v", got)
	}
}

// TestInspectLatin1RecommendsByTheServerAndTheTarget checks that the version of
// the server reaches the recommendation.
func TestInspectLatin1RecommendsByTheServerAndTheTarget(t *testing.T) {
	cfg, db, conn := testDB(t)
	latin1Fixture(t, conn)
	want := "--latin1-as-utf8 " + db + ".allvalid.s"
	for target, ok := range map[string]bool{
		TargetSQLite: true, TargetPostgres: true, TargetMySQL: latin1RewriteSupported(serverVersion(t, conn)),
	} {
		f := c12(t, cfg, db, InspectOptions{Target: target})["allvalid.s"]
		if got := slices.Contains(f.Recommend, want); got != ok {
			t.Errorf("target %s: %+v, want the flag: %v", target, f, ok)
		}
	}
}

// TestInspectLatin1NoScanReadsNoRow checks that --no-scan sends no query of C12
// and says that C12 was left out.
func TestInspectLatin1NoScanReadsNoRow(t *testing.T) {
	cfg, db, conn := testDB(t)
	latin1Fixture(t, conn)
	var sent []string
	fs, err := inspect(context.Background(), cfg, []string{db}, InspectOptions{NoScan: true},
		func(q string) { sent = append(sent, q) })
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range sent {
		if strings.Contains(q, "USING ascii") || strings.Contains(q, "`"+db+"`.`t142` WHERE") {
			t.Errorf("--no-scan sent a query on the rows: %s", q)
		}
	}
	if got := c12ByColumn(db, fs); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	noted := false
	for _, f := range fs {
		if f.Severity == finding.Info && strings.Contains(f.Message, "--no-scan") && strings.Contains(f.Message, "C12") {
			noted = true
		}
	}
	if !noted {
		t.Errorf("no info names C12: %+v", fs)
	}
}

// TestInspectLatin1WithASelectOnlyAccount runs the scan with SELECT only, and
// checks every statement that was sent.
func TestInspectLatin1WithASelectOnlyAccount(t *testing.T) {
	cfg, db, conn := testDB(t)
	latin1Fixture(t, conn)
	acct := catalogAccount(t, cfg, db, conn, "SELECT ON {db}.*")
	var sent []string
	fs, err := inspect(context.Background(), acct, []string{db}, InspectOptions{},
		func(q string) { sent = append(sent, q) })
	if err != nil {
		t.Fatal(err)
	}
	if got := c12ByColumn(db, fs); len(got) != 7 {
		t.Errorf("%+v", got)
	}
	scans := 0
	for _, q := range sent {
		if err := checkReadOnlyStatement(q); err != nil {
			t.Errorf("%v", err)
		}
		if strings.Contains(q, "USING ascii") {
			scans++
		}
	}
	if scans != 6 {
		t.Errorf("one scan for each table with a latin1 column, got %d", scans)
	}
}

// TestInspectLatin1ReportsAColumnNameItCannotSend checks that a column whose name
// the read-only guard refuses is reported, and does not stop the check.
func TestInspectLatin1ReportsAColumnNameItCannotSend(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE h (`id#` int PRIMARY KEY, `a--b` varchar(10) CHARACTER SET latin1,"+
			" s varchar(10) CHARACTER SET latin1, `for update` varchar(10) CHARACTER SET latin1) ENGINE=InnoDB",
		"INSERT INTO h VALUES (1, 0xC3A9, 0xC3A9, 0xC3A9)")
	got := c12(t, cfg, db, InspectOptions{})
	for _, obj := range []string{"h.a--b", "h.for update"} {
		if f := got[obj]; f.Severity != finding.Unknown || !strings.Contains(f.Message, "not read") {
			t.Errorf("%s: %+v", obj, f)
		}
	}
	if f := got["h.s"]; f.Severity != finding.Warn || strings.Contains(f.Message, "example") {
		t.Errorf("h.s is counted, without the key: %+v", f)
	}
	if len(got) != 3 {
		t.Errorf("%+v", got)
	}
}

// TestInspectLatin1ReadsKeysThatNeedMoreThanTheirValue checks a key with a
// column that is read with a second item for its original bytes (cp932, with
// unassigned codes) and a FLOAT column: the values of the two targets are still
// read from their own items, and the examples name the rows in key order.
func TestInspectLatin1ReadsKeysThatNeedMoreThanTheirValue(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE k (c varchar(5) CHARACTER SET cp932, f float, a varchar(10) CHARACTER SET latin1,"+
			" b varchar(10) CHARACTER SET latin1, PRIMARY KEY (c, f)) ENGINE=InnoDB",
		// 82A0 is assigned (hiragana A); 8540 is not, and reads as "?".
		"INSERT INTO k VALUES (_cp932 X'8540', 1.5, 0xC3A9, 0xE9), (_cp932 X'82A0', 2.5, 0xC3A9, 0xC3A9),"+
			" (_cp932 X'82A0', 0.25, 'x', 0xC3A9)")
	got := c12(t, cfg, db, InspectOptions{})
	for obj, want := range map[string]struct{ count, examples string }{
		"k.a": {"has 2 value(s) with non-ASCII bytes, all valid UTF-8", "key `c`='あ', `f`=2.5; key `c`='?', `f`=1.5"},
		"k.b": {"2 value(s) with non-ASCII bytes are valid UTF-8 and 1 are not", "key `c`='?', `f`=1.5"},
	} {
		f := got[obj]
		_, examples, _ := strings.Cut(f.Message, "; examples: ")
		if !strings.Contains(f.Message, want.count) || examples != want.examples {
			t.Errorf("%s: %+v, want %q and the examples %q", obj, f, want.count, want.examples)
		}
	}
}

// TestInspectLatin1EscapesTheKeysOfTheExamples checks that a key value with
// control or format characters is not in a result as it is.
func TestInspectLatin1EscapesTheKeysOfTheExamples(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE esc (k varchar(20) CHARACTER SET utf8mb4 PRIMARY KEY, s varchar(10) CHARACTER SET latin1) ENGINE=InnoDB",
		// ESC ] 0 ; x BEL, then U+009B and U+202E.
		"INSERT INTO esc VALUES (CAST(0x1B5D303B7807C29BE280AE AS CHAR CHARACTER SET utf8mb4), 0xC3A9)")
	f := c12(t, cfg, db, InspectOptions{})["esc.s"]
	if want := `; examples: key ` + "`k`" + `='\x1b]0;x\x07\u{9b}\u{202e}'`; !strings.HasSuffix(f.Message, want) {
		t.Errorf("%q, want the suffix %q", f.Message, want)
	}
}
