package dump

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/checkrun"
	"mysqldance/internal/datafile"
	"mysqldance/internal/finding"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// The check C11 and the dump of --target postgres agree: the dump of a database
// fails exactly where check reports an error, and check only reads.
func TestCheckValuesAgreeWithThePostgresDump(t *testing.T) {
	e := newEnv(t)
	for _, tt := range []struct {
		name  string
		stmts []string
		// column is the column of the table t that C11 reports, if any; other is
		// the ID of another check that reports the failure instead.
		column, other string
	}{
		{name: "clean", stmts: []string{
			"CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(10), b TINYINT(1), x BIT(3), d DATE, at DATETIME)",
			"INSERT INTO t VALUES (1, 'a', 1, b'111', '2020-02-29', '2020-01-01 00:00:00'), (2, NULL, 0, NULL, NULL, NULL)",
			"CREATE TABLE unkeyed (s VARCHAR(10)) ENGINE=MyISAM",
			"INSERT INTO unkeyed VALUES ('a'), ('a')",
			"CREATE VIEW v AS SELECT id, s FROM t",
			"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.s = NEW.s",
		}},
		{name: "NUL", column: "s", stmts: []string{
			"CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(10))",
			"INSERT INTO t VALUES (1, CONCAT('a', CHAR(0 USING utf8mb4)))",
		}},
		{name: "boolean", column: "b", stmts: []string{
			"CREATE TABLE t (id INT PRIMARY KEY, b TINYINT(1))",
			"INSERT INTO t VALUES (1, 2)",
		}},
		{name: "zero date", other: "C09", stmts: []string{
			"CREATE TABLE t (id INT PRIMARY KEY, d DATE)",
			"INSERT INTO t VALUES (1, '0000-00-00'), (2, '2020-00-10')",
		}},
		{name: "invalid date", column: "d", stmts: []string{
			"SET SESSION sql_mode = 'ALLOW_INVALID_DATES'",
			"CREATE TABLE t (id INT PRIMARY KEY, d DATE)",
			"INSERT INTO t VALUES (1, '2020-02-31')",
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := uniqueName(t)
			e.createDB(t, db)
			e.exec(t, "SET SESSION sql_mode = ''")
			e.exec(t, tt.stmts...)
			e.exec(t, "SET SESSION sql_mode = DEFAULT")

			dumpErr := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: t.TempDir(),
				Writer: writer.NewPostgres(datafile.Options{})})
			var sent []string
			fs, err := checkrun.Run(context.Background(), checkrun.Options{Source: e.cfg, DBs: []string{db},
				Target: source.TargetPostgres, Sent: func(q string) { sent = append(sent, q) }})
			if err != nil {
				t.Fatal(err)
			}

			// The case must really fail, or the agreement below proves nothing.
			wantFail := tt.column != "" || tt.other != ""
			if (dumpErr != nil) != wantFail {
				t.Errorf("the dump returned %v, want an error: %v", dumpErr, wantFail)
			}
			var errs []finding.Finding
			for _, f := range fs {
				if f.Severity == finding.Error {
					errs = append(errs, f)
				}
				if f.ID == "C11" {
					if f.Severity == finding.Unknown {
						t.Errorf("unknown result: %+v", f)
					}
				}
			}
			reported := false
			for _, f := range errs {
				switch {
				case tt.column != "" && f.ID == "C11" && f.Object == db+".t."+tt.column:
					reported = true
				case tt.other != "" && f.ID == tt.other && f.Object == db+".t.d":
					reported = true
				default:
					t.Errorf("unexpected error %+v", f)
				}
			}
			if reported != wantFail {
				t.Errorf("check reported the expected error: %v, want %v (errors %+v)", reported, wantFail, errs)
			}
			reads := 0
			for _, q := range sent {
				verb, _, _ := strings.Cut(q, " ")
				switch verb {
				case "SELECT":
					reads++
				case "SHOW", "SET", "ROLLBACK":
				default:
					if q != "START TRANSACTION READ ONLY" {
						t.Errorf("check sent %q", q)
					}
				}
			}
			if reads == 0 {
				t.Error("no statement was recorded")
			}
		})
	}
}

// warnMessages collects the messages of the WARN records of a dump.
type warnMessages struct {
	slog.Handler
	got *[]string
}

func (w warnMessages) Enabled(context.Context, slog.Level) bool { return true }

func (w warnMessages) Handle(_ context.Context, r slog.Record) error {
	// Only the warnings about a database: the others (of the connection, say)
	// are not about what the target carries over.
	aboutDatabase := false
	r.Attrs(func(a slog.Attr) bool {
		aboutDatabase = aboutDatabase || a.Key == "database"
		return true
	})
	if r.Level == slog.LevelWarn && aboutDatabase {
		*w.got = append(*w.got, r.Message)
	}
	return nil
}

func (w warnMessages) WithAttrs([]slog.Attr) slog.Handler { return w }

// The warns of C11 are the warnings of the dump about what the target does not
// carry over, for the same database.
func TestCheckValuesStructureMatchesThePostgresAndSQLiteDump(t *testing.T) {
	e := newEnv(t)
	other, db := uniqueName(t), uniqueName(t)
	e.createDB(t, other)
	e.exec(t, "CREATE TABLE p (id INT PRIMARY KEY) ENGINE=InnoDB")
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(100), p INT,"+
			" at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, KEY pre (s(5)),"+
			" FOREIGN KEY (p) REFERENCES "+sqlvalue.QuoteIdent(other)+".p (id)) ENGINE=InnoDB",
		"CREATE VIEW ok AS SELECT id, s FROM t",
		"CREATE VIEW ng AS SELECT DATE_FORMAT(at, '%Y') AS y FROM t",
		"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.s = NEW.s",
		"CREATE PROCEDURE pr() SELECT 1",
		"CREATE EVENT ev ON SCHEDULE EVERY 1 DAY DO SET @x = 1",
	)
	for _, tt := range []struct {
		target string
		w      writer.Writer
	}{
		{source.TargetPostgres, writer.NewPostgres(datafile.Options{})},
		{source.TargetSQLite, writer.NewSQLite(datafile.Options{})},
		{source.TargetD1, writer.NewD1(datafile.Options{})},
	} {
		t.Run(tt.target, func(t *testing.T) {
			var dumped []string
			if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: t.TempDir(),
				Log: slog.New(warnMessages{slog.DiscardHandler, &dumped}), Writer: tt.w}); err != nil {
				t.Fatal(err)
			}
			fs, err := checkrun.Run(context.Background(), checkrun.Options{Source: e.cfg, DBs: []string{db}, Target: tt.target})
			if err != nil {
				t.Fatal(err)
			}
			var checked []string
			for _, f := range fs {
				if f.ID == "C11" {
					if f.Severity != finding.Warn {
						t.Errorf("unexpected result %+v", f)
					}
					checked = append(checked, f.Message)
				}
			}
			slices.Sort(dumped)
			slices.Sort(checked)
			if !slices.Equal(dumped, checked) {
				t.Errorf("the dump warned\n%q\nbut C11 has\n%q", dumped, checked)
			}
			for _, part := range []string{"`tr`", "`pr`", "`ev`", "`ng`", "`pre`", "ON UPDATE"} {
				if !slices.ContainsFunc(checked, func(m string) bool { return strings.Contains(m, part) }) {
					t.Errorf("no warning with %s: %q", part, checked)
				}
			}
		})
	}
}

// An account that sees a database and may not use it keeps the results of the
// other checks.
func TestCheckValuesOfADatabaseTheAccountCannotUse(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	const user = "c11probe"
	drop := func() { _, _ = e.admin.ExecContext(context.Background(), "DROP USER '"+user+"'@'%'") }
	drop()
	t.Cleanup(drop)
	e.exec(t, "CREATE USER '"+user+"'@'%' IDENTIFIED BY 'c11-Probe-pw1'",
		"GRANT SHOW DATABASES ON *.* TO '"+user+"'@'%'")
	cfg := e.cfg
	cfg.User, cfg.Password = user, "c11-Probe-pw1"
	fs, err := checkrun.Run(context.Background(), checkrun.Options{Source: cfg, DBs: []string{db}, Target: source.TargetPostgres})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(fs, func(f finding.Finding) bool { return f.ID == "C11" && f.Severity == finding.Unknown }) {
		t.Errorf("no unknown result of C11: %+v", fs)
	}
}

// C11 opens a session for each database, and must not repeat the warnings about
// the connection that the first session of check has given.
func TestCheckValuesLogsAConnectionWarningOnce(t *testing.T) {
	e := newEnv(t)
	first, second := uniqueName(t), uniqueName(t)
	e.createDB(t, first)
	e.createDB(t, second)
	cfg := e.cfg
	cfg.TLSLegacyCiphers = true
	if err := cfg.ValidateSSL(); err != nil {
		t.Skipf("this server is reached without TLS: %v", err)
	}
	var log bytes.Buffer
	if _, err := checkrun.Run(context.Background(), checkrun.Options{Source: cfg, DBs: []string{first, second},
		Target: source.TargetPostgres, Log: slog.New(slog.NewTextHandler(&log, nil))}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(log.String(), "forward secrecy"); n != 1 {
		t.Errorf("the TLS warning was logged %d times:\n%s", n, log.String())
	}
}
