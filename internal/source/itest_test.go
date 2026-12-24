package source

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/sqlvalue"
)

// Integration test helpers. Tests that need a server are skipped unless
// MYSQLDANCE_TEST_DSN is set, e.g. root:pw@tcp(127.0.0.1:3306)/

// testConfig converts MYSQLDANCE_TEST_DSN into a Config and also returns the
// DSN for an administrative *sql.DB. It skips the test when the variable is empty.
func testConfig(t *testing.T) (Config, string) {
	t.Helper()
	dsn := os.Getenv("MYSQLDANCE_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQLDANCE_TEST_DSN is not set")
	}
	skipOnTiDB(t, dsn)
	mc, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse MYSQLDANCE_TEST_DSN: %v", err)
	}
	// MYSQLDANCE_TEST_TLS_* are the TLS options an old server needs (MySQL 5.7);
	// MYSQLDANCE_TEST_SSL_MODE=disabled is for a server that cannot use TLS.
	cfg := Config{User: mc.User, Password: mc.Passwd, SSLMode: os.Getenv("MYSQLDANCE_TEST_SSL_MODE"),
		TLSMinVersion:    os.Getenv("MYSQLDANCE_TEST_TLS_MIN_VERSION"),
		TLSLegacyCiphers: os.Getenv("MYSQLDANCE_TEST_TLS_LEGACY_CIPHERS") != ""}
	if mc.Net == "unix" {
		cfg.Socket = mc.Addr
		return cfg, dsn
	}
	host, port, err := net.SplitHostPort(mc.Addr)
	if err != nil {
		t.Fatalf("parse address %q: %v", mc.Addr, err)
	}
	cfg.Host = host
	if cfg.Port, err = strconv.Atoi(port); err != nil {
		t.Fatalf("parse port %q: %v", port, err)
	}
	return cfg, dsn
}

// testDB creates a uniquely named database dropped at cleanup. It returns the
// connection config, the database name and a single pinned connection to it
// for setting up fixtures (so session settings such as time_zone stick).
func testDB(t *testing.T) (Config, string, *sql.Conn) {
	t.Helper()
	cfg, dsn := testConfig(t)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	name := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+name+"`"); err != nil {
			t.Errorf("drop database %s: %v", name, err)
		}
		_ = conn.Close()
	})
	mustExec(t, conn, "CREATE DATABASE `"+name+"`", "USE `"+name+"`")
	return cfg, name, conn
}

// isMariaDB reports whether the test server is MariaDB. Tests use it only to
// skip checks written in MySQL's SHOW CREATE or JSON text, or to run a check
// of MariaDB-only behavior; production code never asks.
func isMariaDB(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	var v string
	if err := conn.QueryRowContext(context.Background(), "SELECT VERSION()").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(strings.ToLower(v), "mariadb")
}

// isMySQL57 reports whether the test server is MySQL 5.7. Tests use it only to
// skip checks of what 5.7 lacks (INVISIBLE columns, functional keys, CHECK,
// show_create_table_verbosity, utf8mb4_0900 collations).
func isMySQL57(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	return strings.HasPrefix(serverVersion(t, conn), "5.7.")
}

// isMySQL56 reports whether the test server is MySQL 5.6.
func isMySQL56(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	return strings.HasPrefix(serverVersion(t, conn), "5.6.")
}

// isMySQL55 reports whether the test server is MySQL 5.5. Tests use it only to
// skip checks of what 5.5 lacks and 5.6 has (fractional seconds,
// CURRENT_TIMESTAMP as a DATETIME default, START TRANSACTION READ ONLY, TLS 1.2).
func isMySQL55(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	return strings.HasPrefix(serverVersion(t, conn), "5.5.")
}

// isMySQLBefore57 reports whether the test server is MySQL 5.5 or 5.6, which
// have no JSON, generated columns or several triggers for one event.
func isMySQLBefore57(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	return isMySQL55(t, conn) || isMySQL56(t, conn)
}

// isMySQL5 reports whether the test server is MySQL 5.5, 5.6 or 5.7, which have
// no INVISIBLE columns, functional keys, CHECK, show_create_table_verbosity
// (before 5.7.22) or utf8mb4_0900 collations.
func isMySQL5(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	return isMySQLBefore57(t, conn) || isMySQL57(t, conn)
}

// testUser names an account of a test: prefix and the random part of the name
// of db, cut to 16 characters, the limit of MySQL 5.5 and 5.6 (5.7 allows 32).
func testUser(prefix, db string) string {
	id := strings.TrimPrefix(db, "mysqldance_test_")
	return prefix + id[:min(len(id), max(0, 16-len(prefix)))]
}

// serverVersion returns SELECT VERSION() of the test server. It is not shared
// with the other test packages on purpose (R-072 in docs/review-decisions.md).
func serverVersion(t *testing.T, conn *sql.Conn) string {
	t.Helper()
	var v string
	if err := conn.QueryRowContext(context.Background(), "SELECT VERSION()").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// skipBeforeMySQL57 skips the test on MySQL 5.5 and 5.6, which lack what the
// fixture needs.
func skipBeforeMySQL57(t *testing.T, conn *sql.Conn, what string) {
	t.Helper()
	if isMySQLBefore57(t, conn) {
		t.Skipf("MySQL 5.5 and 5.6 have no %s", what)
	}
}

func mustExec(t *testing.T, conn *sql.Conn, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := conn.ExecContext(context.Background(), s); err != nil {
			skipIfTiDBRejects(t, conn, s, err)
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// tidbSkips lists the tests that check what TiDB (v8.5.7) lacks or does
// differently, by the pattern of the top-level test name and the reason (B-149).
// They skip only on TiDB: everywhere else the same tests run. A pattern without
// `$` is a prefix: a new test whose name starts with it is skipped on TiDB too,
// so name it differently when it should run there.
var tidbSkips = []struct {
	name   *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`^(TestJobs|TestParallelSnapshot|TestLock|TestFlushTables|TestNoLockOption|TestNonInnoDB|TestExcludedNonInnoDB|TestWarningsNonInnoDB|TestInspectLockPrivilege)`),
		"TiDB has no FLUSH TABLES WITH READ LOCK or FLUSH_TABLES privilege, turns MyISAM into InnoDB, and --jobs above 1 is refused"},
	{regexp.MustCompile(`^TestInspect(SendsOnlyReadOnly|RunsWithAReadOnly|StartTransactionReadOnly|ViewWithoutShowView|HiddenColumn|MissingTriggerPrivilege|HealthyDatabase|Latin1|ZeroDates|ZeroDefault|NoScanSendsNoQuery|ComCounters)`),
		"TiDB rejects START TRANSACTION READ ONLY (error 1235), so mysqldance check does not run on it"},
	{regexp.MustCompile(`^(TestSessionSettingsPinned|TestViewsAndDeps|TestListTablesIsReadOnce)$`),
		"TiDB prints CREATE VIEW with a column list, so its views are not read as MySQL's (out of scope of B-149)"},
	{regexp.MustCompile(`^TestDefs(Checks)?$`), "TiDB drops CHECK constraints, expression keys and FULLTEXT indexes"},
	{regexp.MustCompile(`^TestMaskCatalogReadsChecksAndPartitions$`), "TiDB drops CHECK constraints and has no subpartitions"},
}

// skipOnTiDB skips the test when it is in tidbSkips and the server of dsn is TiDB.
func skipOnTiDB(t *testing.T, dsn string) {
	t.Helper()
	top, _, _ := strings.Cut(t.Name(), "/")
	for _, s := range tidbSkips {
		if !s.name.MatchString(top) {
			continue
		}
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		var v string
		if err := db.QueryRowContext(context.Background(), "SELECT VERSION()").Scan(&v); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(v), "tidb") {
			t.Skip(s.reason)
		}
	}
}

// isTiDB reports whether the test server is TiDB (v8.5.7 was checked). Tests use
// it only to skip checks of what TiDB lacks (triggers, routines, events, INVISIBLE
// columns, GEOMETRY, FLUSH TABLES WITH READ LOCK, --jobs above 1); production
// code never asks.
func isTiDB(t *testing.T, conn *sql.Conn) bool {
	t.Helper()
	return strings.Contains(strings.ToLower(serverVersion(t, conn)), "tidb")
}

// skipIfTiDBRejects skips the test when the test server is TiDB and it refused
// stmt, a statement of the fixture, as unsupported (a syntax error, an unknown
// character set or collation, or "unsupported"). The test needs something TiDB
// lacks; any other failure, and any failure on another server, stays a failure.
func skipIfTiDBRejects(t *testing.T, conn *sql.Conn, stmt string, err error) {
	t.Helper()
	var me *mysql.MySQLError
	if !errors.As(err, &me) {
		return
	}
	// Only the errors seen for the fixtures of this suite on v8.5.7: a syntax
	// error, an unknown character set, an unsupported collation, and an
	// unsupported statement (a stored procedure).
	switch me.Number {
	case 1064, 1115, 1273, 8108:
		if isTiDB(t, conn) {
			t.Skipf("TiDB does not support this fixture: %s: %v", stmt, err)
		}
	}
}

// openSnapshot opens a snapshot of db and closes it at cleanup.
func openSnapshot(t *testing.T, cfg Config, db string) *Snapshot {
	t.Helper()
	s, err := Open(context.Background(), cfg, db)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// warningsOf returns the warnings from Tables().
func warningsOf(t *testing.T, s *Snapshot) []string {
	t.Helper()
	_, warnings, err := s.Tables(context.Background())
	if err != nil {
		t.Fatalf("Tables: %v", err)
	}
	// Every warning of Tables concerns a table, and says which one (B-090).
	msgs := make([]string, len(warnings))
	for i, w := range warnings {
		if w.Table == "" || !strings.Contains(w.Message, sqlvalue.QuoteIdent(w.Table)) {
			t.Errorf("warning %q has Table %q, want the table it is about", w.Message, w.Table)
		}
		msgs[i] = w.Message
	}
	return msgs
}

// tableByName returns the TableInfo named name from Tables().
func tableByName(t *testing.T, s *Snapshot, name string) TableInfo {
	t.Helper()
	tables, _, err := s.Tables(context.Background())
	if err != nil {
		t.Fatalf("Tables: %v", err)
	}
	for _, ti := range tables {
		if ti.Name == name {
			return ti
		}
	}
	t.Fatalf("table %q not found in %v", name, tables)
	return TableInfo{}
}

// rowsOf reads the formatted rows of table name.
func rowsOf(t *testing.T, s *Snapshot, name string) [][]string {
	t.Helper()
	rows, err := s.Rows(context.Background(), tableByName(t, s, name))
	if err != nil {
		t.Fatalf("Rows(%s): %v", name, err)
	}
	// Render the typed values as MySQL literals so the assertions compare the
	// bytes that end up in the output.
	out := make([][]string, len(rows))
	for i, row := range rows {
		out[i] = sqlvalue.Literals(row)
	}
	return out
}
