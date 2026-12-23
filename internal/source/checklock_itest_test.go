package source

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"mysqldance/internal/finding"

	"github.com/go-sql-driver/mysql"
)

// roleAccount creates an account whose RELOAD comes only from a role that is in
// effect at login. It returns false where the server has no roles (MySQL 5.x).
func roleAccount(t *testing.T, cfg Config, db string, conn *sql.Conn) (Config, bool) {
	t.Helper()
	role, user := testUser("lkr_", db), testUser("lku_", db)
	if _, err := conn.ExecContext(context.Background(), "CREATE ROLE '"+role+"'"); err != nil {
		// Only MySQL 5.x has no roles; anywhere else the case must not vanish.
		var me *mysql.MySQLError
		if !errors.As(err, &me) || me.Number != errSyntax || !isMySQL5(t, conn) {
			t.Fatalf("CREATE ROLE: %v", err)
		}
		t.Logf("no roles on this server: %v", err)
		return Config{}, false
	}
	t.Cleanup(func() { mustExec(t, conn, "DROP ROLE '"+role+"'") })
	mustExec(t, conn,
		"GRANT RELOAD ON *.* TO '"+role+"'",
		"CREATE USER '"+user+"'@'%' IDENTIFIED BY 'pw'",
		"GRANT SELECT ON `"+db+"`.* TO '"+user+"'@'%'",
		"GRANT '"+role+"' TO '"+user+"'@'%'",
	)
	t.Cleanup(func() { mustExec(t, conn, "DROP USER '"+user+"'@'%'") })
	// MySQL says TO, MariaDB says FOR.
	if _, err := conn.ExecContext(context.Background(), "SET DEFAULT ROLE '"+role+"' TO '"+user+"'@'%'"); err != nil {
		mustExec(t, conn, "SET DEFAULT ROLE '"+role+"' FOR '"+user+"'@'%'")
	}
	cfg.User, cfg.Password = user, "pw"
	return cfg, true
}

// TestInspectLockPrivilege compares C03 with what the dump does, for accounts
// with RELOAD, without it and with it through a role, and looks at what check
// sent to tell (design document, section 13.6).
func TestInspectLockPrivilege(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE i (a int PRIMARY KEY) ENGINE=InnoDB")

	type account struct {
		name   string
		cfg    Config
		reload bool
	}
	accounts := []account{
		{"without RELOAD", catalogAccount(t, cfg, db, conn, "SELECT, TRIGGER ON {db}.*"), false},
	}
	// catalogAccount names one account for a database, so the second has its own.
	with := testUser("lkw_", db)
	mustExec(t, conn,
		"CREATE USER '"+with+"'@'%' IDENTIFIED BY 'pw'",
		"GRANT SELECT ON `"+db+"`.* TO '"+with+"'@'%'",
		"GRANT RELOAD ON *.* TO '"+with+"'@'%'")
	t.Cleanup(func() { mustExec(t, conn, "DROP USER '"+with+"'@'%'") })
	withCfg := cfg
	withCfg.User, withCfg.Password = with, "pw"
	accounts = append(accounts, account{"with RELOAD", withCfg, true})
	if roleCfg, ok := roleAccount(t, cfg, db, conn); ok {
		accounts = append(accounts, account{"RELOAD through a role", roleCfg, true})
	}

	// inspectC03 runs check, and returns its C03 and its C06.
	inspectC03 := func(t *testing.T, c Config) (finding.Finding, []finding.Finding) {
		t.Helper()
		var sent []string
		fs, err := inspect(context.Background(), c, []string{db}, InspectOptions{}, func(q string) { sent = append(sent, q) })
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range sent {
			first, _, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(q)), " ")
			if err := checkReadOnlyStatement(q); err != nil || first == "FLUSH" || first == "LOCK" || first == "UNLOCK" {
				t.Errorf("check sent %q (%v)", q, err)
			}
		}
		got := byID(fs, "C03")
		if len(got) != 1 {
			t.Fatalf("want one C03: %+v", fs)
		}
		return got[0], byID(fs, "C06")
	}
	// agrees checks that C03 is an error exactly when the dump cannot take the lock.
	agrees := func(t *testing.T, a account, jobs int, needsLock bool) {
		t.Helper()
		c := a.cfg
		c.Jobs = jobs
		f, _ := inspectC03(t, c)
		want := finding.OK
		if needsLock && !a.reload {
			want = finding.Error
		}
		if f.Severity != want {
			t.Errorf("C03 %s, want %s: %s", f.Severity, want, f.Message)
		}
		s, err := Open(context.Background(), c, db)
		if err == nil {
			_ = s.Close()
		}
		if want != finding.Error {
			if err != nil {
				t.Errorf("C03 is %s but the dump gave %v", f.Severity, err)
			}
			return
		}
		var me *mysql.MySQLError
		if !errors.As(err, &me) || me.Number != errAccessDenied || !strings.Contains(err.Error(), "FLUSH TABLES WITH READ LOCK") {
			t.Errorf("C03 is %s, so the dump must be refused the lock, but it gave %v", f.Severity, err)
		}
	}

	for _, a := range accounts {
		t.Run("InnoDB only, "+a.name, func(t *testing.T) {
			agrees(t, a, 1, false)
			agrees(t, a, 2, true)
		})
	}

	mustExec(t, conn, "CREATE TABLE m (a int) ENGINE=MyISAM")
	for _, a := range accounts {
		t.Run("MyISAM, "+a.name, func(t *testing.T) {
			agrees(t, a, 1, true)
			agrees(t, a, 2, true)
			c := a.cfg
			c.NoLock = true
			f, c06 := inspectC03(t, c)
			if f.Severity != finding.OK {
				t.Errorf("--no-lock needs no lock: %+v", f)
			}
			if len(c06) != 1 || c06[0].Severity != finding.Warn {
				t.Errorf("C06 with --no-lock must be a warn: %+v", c06)
			}
		})
	}
}
