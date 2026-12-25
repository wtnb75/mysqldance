package checkrun

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"maps"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// testSource reads the test server from MYSQLDANCE_TEST_DSN and the TLS
// variables that go with it (see Taskfile.yml).
func testSource(t *testing.T) (source.Config, string) {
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
		t.Fatalf("parse address %q: %v", mc.Addr, err)
	}
	cfg.Host = host
	if cfg.Port, err = strconv.Atoi(port); err != nil {
		t.Fatalf("parse port %q: %v", port, err)
	}
	return cfg, dsn
}

// TestCheckRunsWithMarksInNames runs check against a database, tables, a view
// and date columns whose names hold what the read-only guard refuses outside a
// quoted name (B-272).
func TestCheckRunsWithMarksInNames(t *testing.T) {
	cfg, dsn := testSource(t)
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	ctx := context.Background()
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	const marks = "#;--/*'\"`"
	var version string
	if err := conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	dbMarks := marks
	if strings.Contains(version, "TiDB") {
		// TiDB v8.5.7 does not escape a backtick when it selects the database
		// named in the handshake, which the second session of check does.
		dbMarks = strings.ReplaceAll(marks, "`", "")
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf) + dbMarks
	q := sqlvalue.QuoteIdent
	t.Cleanup(func() {
		if _, err := conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+q(db)); err != nil {
			t.Errorf("drop database %s: %v", db, err)
		}
		_ = conn.Close()
	})

	table, view, col := "t"+marks, "v"+marks, "d"+marks
	for _, s := range []string{
		"CREATE DATABASE " + q(db),
		"USE " + q(db),
		"SET SESSION sql_mode = ''",
		"CREATE TABLE " + q(table) + " (id int PRIMARY KEY, " + q(col) + " date, `for update` date, `sleep(x)` date) ENGINE=InnoDB",
		"INSERT INTO " + q(table) + " VALUES (1, '0000-00-00', '2020-00-10', '0000-00-00')," +
			" (2, '0000-00-00', '2020-01-10', NULL), (3, '2020-01-10', NULL, NULL)",
		"CREATE TABLE `into outfile` (id int PRIMARY KEY, d date) ENGINE=InnoDB",
		"INSERT INTO `into outfile` VALUES (1, '0000-00-00')",
		"CREATE VIEW " + q(view) + " AS SELECT id, " + q(col) + " FROM " + q(table),
	} {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	for _, target := range []string{source.TargetMySQL, source.TargetPostgres, source.TargetSQLite, source.TargetD1} {
		fs, err := Run(ctx, Options{Source: cfg, DBs: []string{db}, Target: target})
		if err != nil {
			t.Fatalf("--target %s: %v", target, err)
		}
		counts := map[string]string{}
		for _, f := range fs {
			if f.Severity == finding.Unknown {
				t.Errorf("--target %s: unknown result: %+v", target, f)
			}
			if f.ID == "C09" && f.Scope == finding.Column && strings.Contains(f.Message, "zero or partial date") {
				counts[f.Object], _, _ = strings.Cut(f.Message, " ")
			}
		}
		want := map[string]string{
			db + "." + table + "." + col:     "2",
			db + "." + table + ".for update": "1",
			db + "." + table + ".sleep(x)":   "1",
			db + ".into outfile.d":           "1",
		}
		if !maps.Equal(counts, want) {
			t.Errorf("--target %s: C09 counts %q, want %q", target, counts, want)
		}
	}
}
