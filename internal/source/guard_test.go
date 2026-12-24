package source

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestCheckReadOnlyStatement(t *testing.T) {
	allowed := []string{
		"SELECT VERSION()",
		"  select 1",
		"SHOW SESSION STATUS LIKE 'Ssl_version'",
		"SHOW CREATE TABLE `t`",
		"SET SESSION sql_mode = ''",
		"SET SESSION show_create_table_verbosity = 0",
		"SET time_zone = '+00:00'",
		"SET NAMES utf8mb4",
		"SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ",
		"START TRANSACTION READ ONLY",
		"start transaction read only",
		"ROLLBACK",
		// Names of the server, quoted with backticks, may hold anything.
		"SHOW CREATE TABLE `order#1`",
		"SHOW CREATE TABLE `d--b`.`c;d`",
		"SHOW CREATE VIEW `d/*`.`v*/`",
		"SHOW CREATE DATABASE `x;#`",
		"SELECT `a``b`, `it's`, `say \"x\"`, `back\\slash` FROM `d#`.`t;`",
		"SELECT `for update`, `sleep(x)` FROM `into outfile`",
		"SELECT `a```, ``` -- ` FROM `t`",
		"SHOW GRANTS FOR CURRENT_USER() USING `r#`@`%`",
		"SELECT 'a', \"b\" FROM `t`",
		"SELECT 'it''s' FROM `t`",
		// A parenthesis inside an identifier, or after a name but not next to it.
		"SELECT `sleep(x)` FROM `t`",
		"SHOW COLUMNS FROM `sleep(1)`",
		"SELECT COUNT(`a`) FROM `t` WHERE `a` IN (1)",
	}
	for _, q := range allowed {
		if err := checkReadOnlyStatement(q); err != nil {
			t.Errorf("%q must be allowed: %v", q, err)
		}
	}
	denied := []string{
		"FLUSH TABLES WITH READ LOCK",
		"LOCK TABLES t READ",
		"UNLOCK TABLES",
		"SET GLOBAL max_connections = 1",
		"SET PERSIST max_connections = 1",
		"SET @@GLOBAL.max_connections = 1",
		"set global x = 1",
		"INSERT INTO t VALUES (1)",
		"UPDATE t SET a = 1",
		"DELETE FROM t",
		"CREATE TABLE t (a int)",
		"DROP TABLE t",
		"ALTER TABLE t ADD c int",
		"GRANT SELECT ON *.* TO u",
		"USE db",
		"START TRANSACTION WITH CONSISTENT SNAPSHOT",
		"START TRANSACTION",
		"COMMIT",
		"/* x */ FLUSH TABLES",
		"SELECT 1 INTO OUTFILE '/tmp/x'",
		"SELECT 'x' INTO/**/OUTFILE '/tmp/x'",
		"SELECT 1 -- note",
		"SELECT 1 # note",
		"SELECT * FROM t FOR UPDATE",
		"SELECT * FROM t LOCK IN SHARE MODE",
		"SELECT GET_LOCK('a', 1)",
		"SELECT 1,GET_LOCK('a',60)",
		"SELECT(GET_LOCK('a',60))",
		"SELECT 1 FROM t WHERE x=1 AND(SLEEP(5))",
		"SELECT * FROM t FOR  UPDATE",
		"SET SESSION a=1,GLOBAL b=2",
		"SET SESSION a=1,@@global.max_connections=1",
		"SET NAMES utf8mb4,GLOBAL x=1",
		"SET PASSWORD = 'x'",
		"SET ROLE ALL",
		"SET @x = 1",
		"SET",
		"",
		"SELECT '`' INTO OUTFILE '/tmp/`'",
		"SELECT `a` INTO OUTFILE '/tmp/x'",
		"SELECT `a`INTO OUTFILE '/tmp/x'",
		"SELECT * FROM `t` FOR UPDATE",
		"SHOW CREATE TABLE `t`; DROP TABLE `t`",
		"SELECT `a` -- x",
		"SELECT `a` # x",
		"SELECT /* ` */ 1 INTO OUTFILE '/tmp/`'",
		"SELECT `a",
		"SELECT `a``",
		"SELECT 'a",
		"SELECT \"a",
		"SELECT 'a`'",
		"SELECT \"a`\"",
		"SELECT 'a\\'",
		"SELECT '\\' INTO OUTFILE '/tmp/x'",
		"SELECT ';'",
		"SELECT '--'",
		// A quoted name calls a function as an unquoted one does.
		"SELECT `sleep`(1)",
		"SELECT `get_lock` ('x',0)",
		"SELECT `sleep`\n(1)",
		"SELECT `sleep`\r\n\t\v\f (1)",
		"SELECT `db`.`f`(1)",
		"SELECT `a``b`(1)",
		"SELECT``(1)",
		"SHOW VARIABLES WHERE sleep(1)",
		"SHOW VARIABLES WHERE sleep (1)",
		"SHOW STATUS WHERE get_lock('x',0)",
		"SHOW VARIABLES WHERE `sleep`(1)",
		"SHOW VARIABLES WHERE `db`.`f` (1)",
	}
	for _, q := range denied {
		if err := checkReadOnlyStatement(q); err == nil {
			t.Errorf("%q must be refused", q)
		}
	}
}

// recordingDriver is a database/sql driver that records every statement and
// answers an empty result, so the guard can be tested without a server.
type recordingDriver struct {
	mu   sync.Mutex
	seen []string
}

func (d *recordingDriver) record(q string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seen = append(d.seen, q)
}

func (d *recordingDriver) Open(string) (driver.Conn, error) { return &recordingConn{d: d}, nil }
func (d *recordingDriver) Connect(context.Context) (driver.Conn, error) {
	return &recordingConn{d: d}, nil
}
func (d *recordingDriver) Driver() driver.Driver { return d }

type recordingConn struct{ d *recordingDriver }

func (c *recordingConn) Prepare(q string) (driver.Stmt, error) {
	c.d.record(q)
	return nil, errors.New("prepared statements are not used")
}
func (c *recordingConn) Close() error              { return nil }
func (c *recordingConn) Begin() (driver.Tx, error) { return nil, errors.New("no transactions") }
func (c *recordingConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.d.record(q)
	return driver.ResultNoRows, nil
}
func (c *recordingConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.d.record(q)
	return emptyRows{}, nil
}

type emptyRows struct{}

func (emptyRows) Columns() []string           { return []string{"x"} }
func (emptyRows) Close() error                { return nil }
func (emptyRows) Next(_ []driver.Value) error { return errors.New("EOF") }

func TestGuardConnectorSendsOnlyAllowedStatements(t *testing.T) {
	inner := &recordingDriver{}
	var guarded []string
	db := sql.OpenDB(guardConnector{inner: inner, seen: func(q string) { guarded = append(guarded, q) }})
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET SESSION sql_mode = ''"); err != nil {
		t.Fatalf("allowed exec: %v", err)
	}
	rows, err := conn.QueryContext(ctx, "SELECT VERSION()")
	if err != nil {
		t.Fatalf("allowed query: %v", err)
	}
	_ = rows.Close()

	for _, q := range []string{"FLUSH TABLES WITH READ LOCK", "INSERT INTO t VALUES (1)", "SET GLOBAL a = 1"} {
		if _, err := conn.ExecContext(ctx, q); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("exec %q: want a read-only refusal, got %v", q, err)
		}
		if r, err := conn.QueryContext(ctx, q); err == nil {
			_ = r.Close()
			t.Errorf("query %q must be refused", q)
		}
	}
	// A refused statement never reaches the driver, and every other one is seen.
	want := []string{"SET SESSION sql_mode = ''", "SELECT VERSION()"}
	if strings.Join(inner.seen, "|") != strings.Join(want, "|") {
		t.Errorf("driver saw %q, want %q", inner.seen, want)
	}
	if strings.Join(guarded, "|") != strings.Join(want, "|") {
		t.Errorf("recorder saw %q, want %q", guarded, want)
	}
}
