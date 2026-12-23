package main

import (
	"bytes"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// TestCheckOldServerTLS runs check with --ssl-mode preferred and no TLS option
// against an old server with a certificate (task test:integration:tls): the
// handshake fails, which is a C02 result and exit status 1.
func TestCheckOldServerTLS(t *testing.T) {
	if os.Getenv("MYSQLDANCE_TEST_TLS_CA") == "" {
		t.Skip("MYSQLDANCE_TEST_TLS_CA is not set")
	}
	dsn, err := mysql.ParseDSN(os.Getenv("MYSQLDANCE_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(dsn.Addr)
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		if name == "MYSQL_PWD" {
			return dsn.Passwd
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	code := runCheck([]string{"-h", host, "-P", port, "-u", dsn.User, "--ssl-mode", "preferred", "mysql"},
		getenv, &stdout, &stderr)
	if code != checkFound || !strings.Contains(stdout.String(), "C02") || !strings.Contains(stdout.String(), "--tls-min-version") {
		t.Errorf("check = %d, want %d with a C02 result\nstdout: %s\nstderr: %s", code, checkFound, &stdout, &stderr)
	}
	t.Log(stdout.String())
}
