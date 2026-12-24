package source

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// execErrServer is a server whose every Exec fails with err.
type execErrServer struct{ err error }

func (s execErrServer) Connect(context.Context) (driver.Conn, error) { return execErrConn(s), nil }
func (execErrServer) Driver() driver.Driver                          { return nil }

type execErrConn struct{ err error }

func (execErrConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (execErrConn) Close() error                        { return nil }
func (execErrConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c execErrConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	if c.err != nil {
		return nil, c.err
	}
	return driver.RowsAffected(0), nil
}

// TestStartReadOnly checks which refusals of START TRANSACTION READ ONLY check
// goes on from: a syntax error on every server, and error 1235 on TiDB only,
// which treats READ ONLY as a noop function (B-254).
func TestStartReadOnly(t *testing.T) {
	dialectOf := func(version string) dialect {
		d, err := dialectFor(version)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	tidbServer, mysqlServer := dialectOf("8.0.11-TiDB-v8.5.7"), dialectOf("8.4.0")
	for _, c := range []struct {
		name string
		d    dialect
		err  error
		ok   bool
		warn string // a part of the warning; empty means no warning
	}{
		{"accepted", mysqlServer, nil, true, ""},
		{"syntax error", mysqlServer, &mysql.MySQLError{Number: 1064}, true, "does not know"},
		{"syntax error on TiDB", tidbServer, &mysql.MySQLError{Number: 1064}, true, "does not know"},
		{"1235 on TiDB", tidbServer, &mysql.MySQLError{Number: 1235}, true, "TiDB refuses"},
		{"1235 on MySQL", mysqlServer, &mysql.MySQLError{Number: 1235}, false, ""},
		{"1235 on MariaDB", dialectOf("11.4.2-MariaDB"), &mysql.MySQLError{Number: 1235}, false, ""},
		{"1235 on an unknown version", dialect{}, &mysql.MySQLError{Number: 1235}, false, ""},
		{"another error on TiDB", tidbServer, &mysql.MySQLError{Number: 1045}, false, ""},
		{"not a server error on TiDB", tidbServer, errors.New("broken"), false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := sql.OpenDB(execErrServer{c.err})
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			var log bytes.Buffer
			err = startReadOnly(context.Background(), conn, c.d, slog.New(slog.NewTextHandler(&log, nil)))
			if c.ok && err != nil {
				t.Errorf("startReadOnly = %v, want nil", err)
			}
			if !c.ok && !errors.Is(err, c.err) {
				t.Errorf("startReadOnly = %v, want %v", err, c.err)
			}
			if got := log.String(); c.warn == "" && got != "" || !strings.Contains(got, c.warn) {
				t.Errorf("log = %q, want %q", got, c.warn)
			}
		})
	}
}
