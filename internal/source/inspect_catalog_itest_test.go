package source

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"mysqldance/internal/finding"
)

// catalogAccount creates an account for the test database with the grants
// given (the part after GRANT and before TO), and returns cfg for it. The
// account is dropped with the database.
func catalogAccount(t *testing.T, cfg Config, db string, conn *sql.Conn, grants ...string) Config {
	t.Helper()
	user := testUser("ck_", db)
	stmts := []string{"CREATE USER '" + user + "'@'%' IDENTIFIED BY 'ck-pass'"}
	for _, g := range grants {
		stmts = append(stmts, "GRANT "+strings.ReplaceAll(g, "{db}", "`"+db+"`")+" TO '"+user+"'@'%'")
	}
	mustExec(t, conn, stmts...)
	t.Cleanup(func() { mustExec(t, conn, "DROP USER '"+user+"'@'%'") })
	cfg.User, cfg.Password = user, "ck-pass"
	return cfg
}

// dumpReadError opens a snapshot as cfg does and returns the first error that
// reading db for the schema gives (the tables, the views, then the triggers),
// which is what the dump stops on.
func dumpReadError(t *testing.T, cfg Config, db string) error {
	t.Helper()
	cfg.NoLock = true
	s, err := Open(context.Background(), cfg, db)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	if _, _, err := s.Tables(ctx); err != nil {
		return err
	}
	if _, _, err := s.Views(ctx); err != nil {
		return err
	}
	_, err = s.Triggers(ctx)
	return err
}

// errorsOf returns the findings with the severity error.
func errorsOf(fs []finding.Finding) []finding.Finding {
	var out []finding.Finding
	for _, f := range fs {
		if f.Severity == finding.Error {
			out = append(out, f)
		}
	}
	return out
}

func TestInspectViewWithoutShowViewIsC04(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE t (id int)", "CREATE VIEW v1 AS SELECT id FROM t", "CREATE VIEW v2 AS SELECT id FROM t")
	acct := catalogAccount(t, cfg, db, conn, "SELECT, TRIGGER ON {db}.*")

	fs, err := Inspect(context.Background(), acct, []string{db})
	if err != nil {
		t.Fatal(err)
	}
	c04 := byID(fs, "C04")
	if len(c04) != 2 || c04[0].Object != db+".v1" || c04[1].Object != db+".v2" {
		t.Fatalf("C04 must name every view, sorted: %+v", c04)
	}
	for _, f := range c04 {
		if f.Severity != finding.Error || f.Scope != finding.Table {
			t.Errorf("C04 = %+v", f)
		}
	}
	if len(errorsOf(fs)) != 2 {
		t.Errorf("only the two views are errors: %+v", errorsOf(fs))
	}
	if err := dumpReadError(t, acct, db); err == nil {
		t.Error("the dump must fail for a view without SHOW VIEW, as check says")
	}
}

func TestInspectHiddenColumnIsC05(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE cp (id int, secret int)", "CREATE TABLE cp2 (id int, secret int)", "CREATE TABLE ok (id int)")
	acct := catalogAccount(t, cfg, db, conn, "SELECT ON {db}.ok", "SELECT (id) ON {db}.cp", "SELECT (id) ON {db}.cp2", "TRIGGER ON {db}.*")

	fs, err := Inspect(context.Background(), acct, []string{db})
	if err != nil {
		t.Fatal(err)
	}
	c05 := byID(fs, "C05")
	if len(c05) != 2 || c05[0].Object != db+".cp" || c05[1].Object != db+".cp2" {
		t.Fatalf("C05 must name every table with a hidden column, sorted: %+v", fs)
	}
	for _, f := range c05 {
		if f.Severity != finding.Error || !strings.Contains(f.Message, "`secret`") {
			t.Errorf("C05 must name the hidden column: %+v", f)
		}
	}
	if got := errorsOf(fs); len(got) != 2 {
		t.Errorf("errors: %+v", got)
	}
	if err := dumpReadError(t, acct, db); err == nil {
		t.Error("the dump must fail for a table with a hidden column, as check says")
	}
}

func TestInspectMissingTriggerPrivilegeIsC05(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE t (id int)")
	acct := catalogAccount(t, cfg, db, conn, "SELECT ON {db}.*")

	fs, err := Inspect(context.Background(), acct, []string{db})
	if err != nil {
		t.Fatal(err)
	}
	c05 := byID(fs, "C05")
	if len(c05) != 1 || c05[0].Object != db || c05[0].Scope != finding.Database || c05[0].Severity != finding.Error {
		t.Fatalf("C05 for the missing TRIGGER privilege: %+v", fs)
	}
	if err := dumpReadError(t, acct, db); err == nil {
		t.Error("the dump must fail without the TRIGGER privilege, as check says")
	}
}

func TestInspectHealthyDatabaseHasNoErrorOrWarn(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE i (id int PRIMARY KEY) ENGINE=InnoDB", "CREATE TABLE m (a int) ENGINE=MyISAM",
		"CREATE VIEW v AS SELECT id FROM i")
	for _, who := range []struct {
		name string
		cfg  Config
	}{
		{"root", cfg},
		// RELOAD: the MyISAM table makes a dump take the global read lock (C03).
		{"limited", catalogAccount(t, cfg, db, conn, "SELECT, SHOW VIEW, TRIGGER ON {db}.*", "RELOAD ON *.*")},
	} {
		t.Run(who.name, func(t *testing.T) {
			fs, err := Inspect(context.Background(), who.cfg, []string{db})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range fs {
				// C02 depends on the TLS of the test server, not on the database.
				if f.ID != "C02" && (f.Severity == finding.Error || f.Severity == finding.Warn) {
					t.Errorf("a database with no problem gave %+v", f)
				}
			}
			if err := dumpReadError(t, who.cfg, db); err != nil {
				t.Errorf("the dump succeeds where check has no error, but failed: %v", err)
			}
			c06 := byID(fs, "C06")
			if len(c06) != 1 || c06[0].Severity != finding.Info || c06[0].Object != db+".m" {
				t.Errorf("C06 must be one info for the MyISAM table: %+v", c06)
			}
			for _, id := range []string{"C04", "C07"} {
				if got := byID(fs, id); len(got) != 0 {
					t.Errorf("%s: %+v", id, got)
				}
			}
		})
	}
}

func TestInspectUnsupportedTableTypeIsC07(t *testing.T) {
	cfg, db, conn := testDB(t)
	if !isMariaDB(t, conn) {
		t.Skip("SEQUENCE is MariaDB's")
	}
	mustExec(t, conn, "CREATE TABLE t (id int)", "CREATE SEQUENCE s1", "CREATE SEQUENCE s2")

	fs, err := Inspect(context.Background(), cfg, []string{db})
	if err != nil {
		t.Fatal(err)
	}
	c07 := byID(fs, "C07")
	if len(c07) != 2 || c07[0].Object != db+".s1" || c07[1].Object != db+".s2" || c07[0].Severity != finding.Error {
		t.Fatalf("C07 must name every object: %+v", c07)
	}
	if err := dumpReadError(t, cfg, db); err == nil || !strings.Contains(err.Error(), "SEQUENCE") {
		t.Errorf("the dump must fail for a SEQUENCE, as check says: %v", err)
	}
}
