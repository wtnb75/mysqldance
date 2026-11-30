package source

import (
	"context"
	"database/sql"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// TestSessionSettingsPinned opens a snapshot on a connection whose session
// starts with a hostile sql_mode (set by the driver on connect, never
// globally), so the test fails whatever the server default is unless start()
// resets the session settings that change SHOW CREATE output and values.
func TestSessionSettingsPinned(t *testing.T) {
	_, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE t (id INT PRIMARY KEY, c CHAR(5))",
		"INSERT INTO t VALUES (1, 'ab')",
		"CREATE VIEW v AS SELECT id, c FROM t",
	)

	_, dsn := testConfig(t)
	mc, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	mc.InterpolateParams = true
	mc.Params = map[string]string{
		"sql_mode":              "'ANSI_QUOTES,PAD_CHAR_TO_FULL_LENGTH'",
		"sql_quote_show_create": "0",
		"max_sort_length":       "4",
	}
	// MariaDB, MySQL 5.6 and 5.7.21 and earlier have no
	// show_create_table_verbosity (pinSession ignores the error of the SET there), so
	// they cannot be tested for it. The variable is probed, not read from the
	// version, so 5.7.22 and later (B-141) are covered.
	var probe int
	pinsVerbosity := conn.QueryRowContext(context.Background(),
		"SELECT @@session.show_create_table_verbosity").Scan(&probe) == nil
	if pinsVerbosity {
		// Adds ROW_FORMAT=DYNAMIC (the default) to SHOW CREATE TABLE.
		mc.Params["show_create_table_verbosity"] = "1"
	}
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		t.Fatal(err)
	}
	sdb := sql.OpenDB(connector)
	ctx := context.Background()
	s, err := start(ctx, sdb, []string{db}, false, 1, 0, 0, slog.New(slog.DiscardHandler))
	if err != nil {
		_ = sdb.Close()
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	var mode string
	var quote int
	if err := s.conn.QueryRowContext(ctx,
		"SELECT @@session.sql_mode, @@session.sql_quote_show_create").Scan(&mode, &quote); err != nil {
		t.Fatal(err)
	}
	if mode != "" || quote != 1 {
		t.Errorf("snapshot session sql_mode = %q, sql_quote_show_create = %d; want '', 1", mode, quote)
	}
	var sortLen int
	if err := s.conn.QueryRowContext(ctx, "SELECT @@session.max_sort_length").Scan(&sortLen); err != nil {
		t.Fatal(err)
	}
	if sortLen != 8388608 {
		t.Errorf("snapshot session max_sort_length = %d, want 8388608", sortLen)
	}
	if pinsVerbosity {
		var verbosity int
		if err := s.conn.QueryRowContext(ctx, "SELECT @@session.show_create_table_verbosity").Scan(&verbosity); err != nil {
			t.Fatal(err)
		}
		if verbosity != 0 {
			t.Errorf("snapshot session show_create_table_verbosity = %d, want 0", verbosity)
		}
	}

	ti := tableByName(t, s, "t")
	if !strings.HasPrefix(ti.Create, "CREATE TABLE `t` (\n  `id` int") || strings.Contains(ti.Create, `"`) ||
		strings.Contains(ti.Create, "ROW_FORMAT=") {
		t.Errorf("table Create = %q, want backtick-quoted identifiers and no default ROW_FORMAT", ti.Create)
	}
	views, _, err := s.Views(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || !strings.Contains(views[0].Create, "VIEW `v` AS select `t`.`id`") ||
		strings.Contains(views[0].Create, `"`) {
		t.Errorf("Views = %q, want backtick-quoted identifiers", views)
	}
	create, err := s.CreateDatabase(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(create, "CREATE DATABASE `"+db+"`") {
		t.Errorf("CreateDatabase = %q, want backtick-quoted name", create)
	}
	// PAD_CHAR_TO_FULL_LENGTH would return 'ab   '.
	if got, want := rowsOf(t, s, "t"), [][]string{{"1", "'ab'"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
}
