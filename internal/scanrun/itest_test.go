package scanrun

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"net"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/dump"
	"mysqldance/internal/mask"
	"mysqldance/internal/source"
)

// testServer returns the config and DSN of MYSQLDANCE_TEST_DSN, and skips the
// test without it.
func testServer(t *testing.T) (source.Config, string) {
	t.Helper()
	dsn := os.Getenv("MYSQLDANCE_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQLDANCE_TEST_DSN is not set")
	}
	mc, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse MYSQLDANCE_TEST_DSN: %v", err)
	}
	cfg := source.Config{User: mc.User, Password: mc.Passwd, SSLMode: os.Getenv("MYSQLDANCE_TEST_SSL_MODE"),
		TLSMinVersion:    os.Getenv("MYSQLDANCE_TEST_TLS_MIN_VERSION"),
		TLSLegacyCiphers: os.Getenv("MYSQLDANCE_TEST_TLS_LEGACY_CIPHERS") != ""}
	if mc.Net == "unix" {
		cfg.Socket = mc.Addr
		return cfg, dsn
	}
	host, port, err := net.SplitHostPort(mc.Addr)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host = host
	if cfg.Port, err = strconv.Atoi(port); err != nil {
		t.Fatal(err)
	}
	return cfg, dsn
}

// isMySQLBefore57 reports whether the server of db is MySQL 5.5 or 5.6. It is
// not shared with the other test packages on purpose (R-072 in
// docs/review-decisions.md).
func isMySQLBefore57(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var v string
	if err := db.QueryRowContext(context.Background(), "SELECT VERSION()").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return strings.HasPrefix(v, "5.5.") || strings.HasPrefix(v, "5.6.")
}

// Run on a server: known addresses and phone numbers are found, in tables with
// and without a key; binary, bit and generated columns, views and excluded
// tables are not read; and neither the report nor the log holds a value.
func TestExecuteOnAServer(t *testing.T) {
	cfg, dsn := testServer(t)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	// MySQL 5.5 and 5.6 have no generated columns: gen is a plain column there,
	// left NULL, so the findings are the same.
	genType := "VARCHAR(60) AS (CONCAT(mail, 'x')) STORED"
	if isMySQLBefore57(t, admin) {
		genType = "VARCHAR(60)"
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+db+"`")
		_ = conn.Close()
	})
	for _, stmt := range []string{
		"CREATE DATABASE `" + db + "`",
		"USE `" + db + "`",
		// users has a key; contact has none (EachRow would sort it through extsort).
		"CREATE TABLE users (id INT PRIMARY KEY, mail VARCHAR(60), tel VARCHAR(20), memo TEXT, raw BLOB, flags BIT(8), gen " + genType + ")",
		"INSERT INTO users (id, mail, tel, memo, raw, flags) VALUES " +
			"(1,'alice.secret@example.com','090-1234-5678','write to bob.secret@example.org or carol.secret@example.org','dave.secret@example.net',b'1')," +
			"(2,NULL,'not a number',NULL,'erin.secret@example.net',b'0')," +
			"(3,'plain','03-1234-5678','nothing',NULL,NULL)",
		"CREATE TABLE contact (mail VARCHAR(60), kind ENUM('a','b'))",
		"INSERT INTO contact VALUES ('frank.secret@example.com','a'),('frank.secret@example.com','b'),(NULL,'a')",
		"CREATE TABLE skipped (mail VARCHAR(60))",
		"INSERT INTO skipped VALUES ('gina.secret@example.com')",
		"CREATE VIEW v_users AS SELECT mail FROM users",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	got, err := Execute(ctx, Options{
		Source: cfg, DBs: []string{db}, ExcludeTables: []string{db + ".skipped"},
		Config: piiConfig(t), Log: log,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var have []string
	for _, f := range got {
		have = append(have, strings.Join([]string{f.Table, f.Column, f.Rule, strconv.FormatInt(f.Rows, 10), strconv.FormatInt(f.Scanned, 10)}, ":"))
	}
	want := []string{
		"contact:mail:pii-email:2:2",
		"users:mail:pii-email:1:2",
		"users:memo:pii-email:1:2",
		"users:tel:pii-phone-jp:2:3",
	}
	if strings.Join(have, " ") != strings.Join(want, " ") {
		t.Fatalf("findings = %v\nwant       %v", have, want)
	}
	var out bytes.Buffer
	if err := WriteTable(&out, got); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(&out, got); err != nil {
		t.Fatal(err)
	}
	// A failed run names the table and holds no value either.
	_, err = Execute(ctx, Options{Source: cfg, DBs: []string{db + "_missing"}, Config: piiConfig(t), Log: log})
	if err == nil {
		t.Error("a missing database was scanned")
	} else {
		out.WriteString(err.Error())
	}
	for _, v := range []string{"secret", "example.", "090-", "-1234-", "alice", "bob", "carol", "dave", "erin", "frank", "gina"} {
		if strings.Contains(out.String(), v) || strings.Contains(logs.String(), v) {
			t.Errorf("the output or the log holds %q:\nout:\n%s\nlog:\n%s", v, out.String(), logs.String())
		}
	}
}

// B-179: with masking rules for some of the columns only, the findings of those
// columns are masked and the others are not.
func TestExecuteMarksWhatTheRulesCoverOnAServer(t *testing.T) {
	cfg, dsn := testServer(t)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	// The test is about the findings inside a JSON document, so nothing of it is
	// left on MySQL 5.5 and 5.6, which have no JSON type: it skips there.
	if isMySQLBefore57(t, admin) {
		t.Skip("MySQL 5.5 and 5.6 have no JSON type, which this test reads by path")
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+db+"`")
		_ = conn.Close()
	})
	for _, stmt := range []string{
		"CREATE DATABASE `" + db + "`",
		"USE `" + db + "`",
		"CREATE TABLE users (id INT PRIMARY KEY, mail VARCHAR(60), alt VARCHAR(60), memo VARCHAR(60), doc JSON)",
		"INSERT INTO users VALUES (1,'alice.secret@example.com','bob.secret@example.org','carol.secret@example.net'," +
			"'{\"a\":{\"mail\":\"dave.secret@example.com\"},\"b\":\"erin.secret@example.com\"}')",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	rules, err := mask.Parse([]byte("version: 1\nrules:\n"+
		"  "+db+".users.mail:\n    use: fixed\n    value: x\n"+
		"  "+db+".users.alt:\n    use: keep\n"+
		"  "+db+".users.doc:\n    paths:\n      $.a:\n        use: nullify\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	got, err := Execute(ctx, Options{Source: cfg, DBs: []string{db}, Config: piiConfig(t), Rules: rules})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var have []string
	for _, f := range got {
		have = append(have, f.Column+f.Path+":"+strconv.FormatBool(f.Masked))
	}
	want := []string{"alt:false", "doc$.a.mail:true", "doc$.b:false", "mail:true", "memo:false"}
	if strings.Join(have, " ") != strings.Join(want, " ") {
		t.Errorf("findings = %v\nwant       %v", have, want)
	}
	if Unmasked(got) != 3 {
		t.Errorf("Unmasked = %d, want 3", Unmasked(got))
	}
	// A rule that does not fit the catalog fails before anything is read.
	bad, err := mask.Parse([]byte("version: 1\nrules:\n  "+db+".users.nope:\n    use: keep\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(ctx, Options{Source: cfg, DBs: []string{db}, Config: piiConfig(t), Rules: bad}); err == nil {
		t.Error("a rule for a column that does not exist was accepted")
	}
}

// A sample on a server: the same data gives the same report, a share of the rows
// is read (by the key, or by the columns when there is none), and 100 reads all.
func TestExecuteSampleOnAServer(t *testing.T) {
	cfg, dsn := testServer(t)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+db+"`")
		_ = conn.Close()
	})
	for _, stmt := range []string{
		"CREATE DATABASE `" + db + "`",
		"USE `" + db + "`",
		"CREATE TABLE keyed (id INT PRIMARY KEY, mail VARCHAR(60), raw BLOB)",
		"CREATE TABLE nokey (mail VARCHAR(60), n INT)",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for i := range 400 {
		n := strconv.Itoa(i)
		for _, stmt := range []string{
			"INSERT INTO keyed VALUES (" + n + ", 'user" + n + ".secret@example.com', 'x')",
			"INSERT INTO nokey VALUES ('user" + n + ".secret@example.com', " + n + ")",
		} {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	scanned := func(percent int) []Finding {
		got, err := Execute(ctx, Options{Source: cfg, DBs: []string{db}, Config: piiConfig(t), SamplePercent: percent})
		if err != nil {
			t.Fatalf("Execute(%d): %v", percent, err)
		}
		return got
	}
	a, b := scanned(20), scanned(20)
	if len(a) != 2 || len(b) != 2 {
		t.Fatalf("findings = %v, %v", a, b)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("two runs differ: %+v vs %+v", a[i], b[i])
		}
		if a[i].SamplePercent != 20 || a[i].Scanned < 20 || a[i].Scanned > 160 || a[i].Rows != a[i].Scanned {
			t.Errorf("finding = %+v, want about 20%% of 400 rows", a[i])
		}
	}
	for _, p := range []int{0, 100} {
		for _, f := range scanned(p) {
			if f.Scanned != 400 {
				t.Errorf("percent %d: %+v, want every row", p, f)
			}
		}
	}
}

// B-183: the draft of masking rules for what a scan found on a server is a rule
// file that the same server accepts (Execute checks it against the catalog), the
// same data gives the same draft, and a file that is there is not overwritten.
func TestExecuteSuggestOnAServer(t *testing.T) {
	cfg, dsn := testServer(t)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	if isMySQLBefore57(t, admin) {
		t.Skip("MySQL 5.5 and 5.6 have no JSON type, which this test reads by path")
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+db+"`")
		_ = conn.Close()
	})
	for _, stmt := range []string{
		"CREATE DATABASE `" + db + "`",
		"USE `" + db + "`",
		"CREATE TABLE users (id INT PRIMARY KEY, mail VARCHAR(60), memo VARCHAR(60), num INT, doc JSON)",
		"INSERT INTO users VALUES (1,'alice.secret@example.com','carol.secret@example.net',3," +
			"'{\"a\":{\"mail\":\"dave.secret@example.com\"},\"b\":\"erin.secret@example.com\"}')",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	dir := t.TempDir()
	first := dir + "/first.yml"
	opt := Options{Source: cfg, DBs: []string{db}, Config: piiConfig(t), SuggestPath: first}
	if _, err := Execute(ctx, opt); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	draft, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\"" + db + ".users.mail\":\n    use: hash_email\n",
		"\"" + db + ".users.memo\":\n    use: hash_email\n",
		"\"" + db + ".users.doc\":\n    paths:\n",
	} {
		if !strings.Contains(string(draft), want) {
			t.Errorf("the draft lacks %q:\n%s", want, draft)
		}
	}
	// The server accepts the draft as masking rules, and every finding is then masked.
	rules, err := mask.Load(first, mask.DefaultRegistry())
	if err != nil {
		t.Fatalf("the draft does not load: %v\n%s", err, draft)
	}
	opt.SuggestPath, opt.Rules = dir+"/second.yml", rules
	found, err := Execute(ctx, opt)
	if err != nil {
		t.Fatalf("the server does not accept the draft: %v\n%s", err, draft)
	}
	if n := Unmasked(found); n != 0 {
		t.Errorf("%d findings are not masked by their own draft:\n%s", n, draft)
	}
	// With the rules, nothing is left to suggest.
	if second, err := os.ReadFile(opt.SuggestPath); err != nil || strings.Contains(string(second), "use:") {
		t.Errorf("the second draft = %q, %v", second, err)
	}
	// The same data gives the same draft, and a file that is there is not overwritten.
	opt.Rules, opt.SuggestPath = nil, dir+"/third.yml"
	if _, err := Execute(ctx, opt); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(opt.SuggestPath); err != nil || !bytes.Equal(again, draft) {
		t.Errorf("the draft is not the same (%v):\n%s", err, again)
	}
	if _, err := Execute(ctx, opt); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("an existing file: %v", err)
	}
}

// B-193: the files that a dump of a database writes are scanned with the same
// result as the database itself, down to the table, column and counts, whatever
// the values hold: quotes and backslashes, a NULL, a binary column, a generated
// column and an invisible one.
func TestExecuteOnADumpDirGivesTheFindingsOfTheDatabase(t *testing.T) {
	cfg, dsn := testServer(t)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	genType := "VARCHAR(60) AS (CONCAT(mail, 'x')) STORED"
	if isMySQLBefore57(t, admin) {
		genType = "VARCHAR(60)"
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+db+"`")
		_ = conn.Close()
	})
	for _, stmt := range []string{
		"CREATE DATABASE `" + db + "`",
		"USE `" + db + "`",
		"CREATE TABLE users (id INT PRIMARY KEY, mail VARCHAR(60), tel VARCHAR(20), memo TEXT, raw BLOB, flags BIT(8), gen " + genType + ")",
		"INSERT INTO users (id, mail, tel, memo, raw, flags) VALUES " +
			"(1,'alice.secret@example.com','090-1234-5678','it''s bob.secret@example.org \\\\ carol.secret@example.org\nline','dave.secret@example.net',b'1')," +
			"(2,NULL,'not a number',NULL,'erin.secret@example.net',b'0')," +
			"(3,'plain','03-1234-5678','',NULL,NULL)",
		"CREATE TABLE contact (mail VARCHAR(60), kind ENUM('a','b'))",
		"INSERT INTO contact VALUES ('frank.secret@example.com','a'),('frank.secret@example.com','b'),(NULL,'a')",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	dir := t.TempDir()
	dcfg := cfg
	dcfg.Jobs = 1
	if err := dump.Run(ctx, dump.Options{Source: dcfg, DBs: []string{db}, OutDir: dir, Log: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatalf("dump: %v", err)
	}
	fromDB, err := Execute(ctx, Options{Source: cfg, DBs: []string{db}, Config: piiConfig(t)})
	if err != nil {
		t.Fatalf("Execute on the database: %v", err)
	}
	fromDump, err := Execute(ctx, Options{DumpDir: dir, DBs: []string{db}, Config: piiConfig(t)})
	if err != nil {
		t.Fatalf("Execute on the dump: %v", err)
	}
	if len(fromDB) == 0 {
		t.Fatal("the database has no finding")
	}
	if !reflect.DeepEqual(fromDB, fromDump) {
		t.Errorf("findings of the dump = %+v\nwant (the database's) %+v", fromDump, fromDB)
	}
	all, err := Execute(ctx, Options{DumpDir: dir, Config: piiConfig(t)})
	if err != nil || !reflect.DeepEqual(all, fromDB) {
		t.Errorf("without a database name: %+v, %v", all, err)
	}
}
