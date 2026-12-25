package source

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
)

// errSyntax is MySQL error 1064 (ER_PARSE_ERROR).
const errSyntax = 1064

// errNotSupportedYet is MySQL error 1235 (ER_NOT_SUPPORTED_YET).
const errNotSupportedYet = 1235

// Inspect runs the checks of mysqldance check that need a connection only
// (design document, section 13): C01 (the version and the dialect), C02 (TLS),
// C03 (the privilege for the global read lock), C14 (the databases), C04 to
// C07, C09, C12, C13, C16 and C17 (the catalog of each database that exists,
// and for C09, C12 and C17 its rows unless opt.NoScan), and C10
// (lower_case_table_names). C11 is not here: package checkrun has the writers. It returns every result, where Open
// stops at the first error. A failure that is a result (an unsupported version, a TLS
// handshake that failed, a missing database) is a finding; a failure that stops
// the check from running (no connection, a wrong password, a broken query) is
// the error.
//
// The connection is read-only by construction (section 13.6): every statement
// goes through checkReadOnlyStatement, and the session works inside
// START TRANSACTION READ ONLY where the server has it (TiDB refuses it). No lock
// is taken and no snapshot is started. cfg.Jobs and NoLock are the --jobs and --no-lock of the
// dump asked about (C03 and C06); cfg.ExcludeTables does not matter here.
func Inspect(ctx context.Context, cfg Config, dbs []string) ([]finding.Finding, error) {
	return InspectWith(ctx, cfg, dbs, InspectOptions{})
}

// InspectWith is Inspect for the dump that opt describes: its target, and
// whether the rows are read (section 13.3).
func InspectWith(ctx context.Context, cfg Config, dbs []string, opt InspectOptions) ([]finding.Finding, error) {
	return inspect(ctx, cfg, dbs, opt, opt.Sent)
}

// inspect is Inspect with seen, which the tests use to see every statement that
// was sent.
func inspect(ctx context.Context, cfg Config, dbs []string, opt InspectOptions, seen func(string)) (fs []finding.Finding, err error) {
	if len(dbs) == 0 {
		return nil, errors.New("no database to check")
	}
	if err := validateTimeouts(cfg); err != nil {
		return nil, err
	}
	mc, lg, err := driverConfig(cfg)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, err
	}
	sdb := sql.OpenDB(guardConnector{inner: tlsHintConnector{connector, cfg}, seen: seen})
	// One session: the settings and the read-only transaction belong to it.
	sdb.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, sdb.Close()) }()

	conn, err := connWithin(ctx, sdb, cfg.ConnectTimeout)
	if err != nil {
		// A failed handshake is a result, and is never retried in plaintext (R-006).
		if f, ok := connectFinding(cfg, err); ok {
			return []finding.Finding{f}, nil
		}
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	lg.Info("connected for check")
	defer func() {
		// The same bounded cleanup as Snapshot.Close; ending the connection ends
		// the transaction anyway.
		// Best effort: every result is in hand by now, and a failed ROLLBACK
		// must not discard them (the connection is closed right after).
		cctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		if opt.atEnd != nil {
			opt.atEnd(cctx, conn)
		}
		if _, rerr := conn.ExecContext(cctx, "ROLLBACK"); rerr != nil {
			lg.Debug("ROLLBACK at the end of check failed", "error", rerr)
		}
		if cerr := conn.Close(); cerr != nil {
			lg.Debug("closing the connection of check failed", "error", cerr)
		}
	}()

	var version string
	if err := conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	fs = append(fs, versionFindings(version)...)
	// The dialect decides which session settings exist. A version that is
	// refused is a finding (above), and the checks that follow read nothing that
	// sql_mode or the character set changes (R-271 in docs/review-decisions.md).
	d, derr := dialectFor(version)
	if derr == nil {
		if err := pinSession(ctx, conn, d); err != nil {
			return nil, err
		}
	}
	if err := startReadOnly(ctx, conn, d, lg); err != nil {
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}

	sslVersion, err := sslStatus(ctx, conn)
	if err != nil {
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	fs = append(fs, sslFinding(cfg.SSLMode, cfg.Socket != "", sslVersion))

	dfs, err := databaseFindings(ctx, conn, dbs)
	if err != nil {
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	fs = append(fs, dfs...)
	if derr != nil {
		// The version is refused (C01): no query of the catalog is made for it.
		return fs, nil
	}
	// The catalog checks go through the databases that exist, in order.
	var checked []string
	var names []databaseTables
	for _, f := range dfs {
		if f.ID != "C14" || f.Severity != finding.OK {
			continue
		}
		checked = append(checked, f.Object)
		snap := checkSnapshot(conn, d, version, f.Object, lg)
		snap.noLock = cfg.NoLock
		snap.largeTableRows = largeTableRowsOrDefault(cfg.LargeTableRows)
		cfs, err := snap.catalogFindings(ctx, opt)
		if err != nil {
			return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
		}
		fs = append(fs, cfs...)
		names = append(names, databaseTables{name: f.Object, tables: snap.baseTables})
	}
	if len(checked) == 0 {
		// Every database was reported by C14: C09, C12 and C17 do not run, so neither
		// do the server-wide notes, C10, nor C03.
		return fs, nil
	}
	// A server without a global read lock (TiDB) has no privilege for it to check.
	if !d.noGlobalLock {
		f, err := checkSnapshot(conn, d, version, checked[0], lg).serverLockFinding(ctx, cfg, checked)
		if err != nil {
			return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
		}
		fs = append(fs, f)
	}
	lctn, err := lowerCaseTableNames(ctx, conn)
	if err != nil {
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	fs = append(fs, caseNameFindings(lctn, opt.CaseSafeNames, names)...)
	zf, found, err := zeroDateSettings(ctx, conn)
	if err != nil {
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	if found {
		fs = append(fs, zf)
	}
	if opt.NoScan {
		fs = append(fs, noScanFinding(opt))
	}
	return fs, nil
}

// startReadOnly begins a read-only transaction, so that the server itself
// refuses a write (design document, section 13.6, item 2). A server that does
// not know the statement (a syntax error), and TiDB that refuses it as a noop
// function (error 1235), go without it, and say so in the log: only the guard
// of the statements covers them. d is the dialect of the server, the zero value
// for a version that is refused.
func startReadOnly(ctx context.Context, conn *sql.Conn, d dialect, lg *slog.Logger) error {
	_, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY")
	var me *mysql.MySQLError
	if errors.As(err, &me) && me.Number == errSyntax {
		lg.Warn("the server does not know START TRANSACTION READ ONLY; check goes on without it")
		return nil
	}
	if d.name == "tidb" && errors.As(err, &me) && me.Number == errNotSupportedYet {
		lg.Warn("TiDB refuses START TRANSACTION READ ONLY (error 1235); check goes on without it, " +
			"so the server does not refuse a write")
		return nil
	}
	return err
}

// OpenCheckSnapshot opens a session of check with db as its default database, as
// the dump has it after USE (SHOW CREATE VIEW then leaves names of db
// unqualified): guarded, with the settings of the dump and in a read-only
// transaction. No lock is taken. The caller calls done when it has read what it
// needs; sent is as InspectOptions.Sent. db must exist. It is called after
// InspectWith for the same cfg, so the warnings about the connection that
// InspectWith gave are not logged again.
func OpenCheckSnapshot(ctx context.Context, cfg Config, db string, sent func(string)) (s *Snapshot, done func(), err error) {
	cfg.tlsWarned = true
	mc, lg, err := driverConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	mc.DBName = db
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, nil, err
	}
	sdb := sql.OpenDB(guardConnector{inner: tlsHintConnector{connector, cfg}, seen: sent})
	sdb.SetMaxOpenConns(1)
	conn, err := connWithin(ctx, sdb, cfg.ConnectTimeout)
	if err != nil {
		return nil, nil, errors.Join(withReadTimeoutHint(err, cfg.ReadTimeout), sdb.Close())
	}
	done = func() {
		// Best effort, as in inspect: the connection is closed right after.
		cctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		if _, rerr := conn.ExecContext(cctx, "ROLLBACK"); rerr != nil {
			lg.Debug("ROLLBACK at the end of check failed", "error", rerr)
		}
		if cerr := errors.Join(conn.Close(), sdb.Close()); cerr != nil {
			lg.Debug("closing the connection of check failed", "error", cerr)
		}
	}
	// The snapshot logs nothing: what it would warn about (the privileges that
	// are not checked), InspectWith has already logged for db.
	s = checkSnapshot(conn, dialect{}, "", db, slog.New(slog.DiscardHandler))
	// noLock: Tables must not fail for a table that is not InnoDB (C06 reports it).
	s.noLock, s.readTimeout = true, cfg.ReadTimeout
	s.largeTableRows = largeTableRowsOrDefault(cfg.LargeTableRows)
	err = s.detectDialect(ctx)
	if err == nil {
		err = pinSession(ctx, conn, s.dialect)
	}
	if err == nil {
		// Its warning, for a server that goes without the statement, is InspectWith's.
		err = startReadOnly(ctx, conn, s.dialect, slog.New(slog.DiscardHandler))
	}
	if err != nil {
		done()
		return nil, nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	return s, done, nil
}

// confirmed tells whether check was tried on this version of the server. It
// follows the README's Compatibility table except for 5.5.62, which is tested
// for the dump but not for check.
func confirmed(version string, d dialect) bool {
	if d.name == "mariadb" {
		// "5.5.5-11.4.2-MariaDB": older replication protocols put a fixed prefix first.
		v := strings.TrimPrefix(version, "5.5.5-")
		return strings.HasPrefix(v, "10.11.") || strings.HasPrefix(v, "11.4.")
	}
	if d.name == "tidb" {
		// "8.0.11-TiDB-v8.5.7": the MySQL version in front is a fixed 8.0.11.
		return strings.HasSuffix(strings.ToLower(version), "-tidb-v8.5.7")
	}
	var major, minor, patch int
	n, _ := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch)
	switch {
	case n == 3 && major == 9 && minor == 7:
		return patch == 4
	case n >= 2 && major == 8:
		return minor == 0 || minor == 4
	case n == 3 && major == 5 && minor == 7:
		return patch == 44
	case n == 3 && major == 5 && minor == 6:
		return patch == 51
	}
	return false
}

// versionFindings is the check C01: the dialect that the dump would use for a
// server that reports version, and whether check was tried on that version. A version the dump refuses is an error with the message of dialectFor.
func versionFindings(version string) []finding.Finding {
	d, err := dialectFor(version)
	if err != nil {
		return []finding.Finding{{ID: "C01", Severity: finding.Error, Scope: finding.Server, Message: err.Error()}}
	}
	f := finding.Finding{ID: "C01", Severity: finding.OK, Scope: finding.Server,
		Message: fmt.Sprintf("server version %s is read as %s", version, d.name)}
	if !confirmed(version, d) {
		f.Severity = finding.Info
		f.Message += "; this version is not tested, or is tested for the dump only (see Compatibility in the README)"
	}
	out := []finding.Finding{f}
	switch d.name {
	case "mysql57":
		out = append(out, finding.Finding{ID: "C01", Severity: finding.Info, Scope: finding.Server,
			Message: "MySQL 5.5, 5.6 and 5.7 keep their own form in SHOW CREATE (int(11), latin1) and the dump is not converted; see Compatibility in the README for the restore destinations tried"})
	case "mariadb":
		out = append(out, finding.Finding{ID: "C01", Severity: finding.Info, Scope: finding.Server,
			Message: "MariaDB keeps its own form in SHOW CREATE and its own collations; the dump is for restoring into MariaDB"})
	case "tidb":
		out = append(out, finding.Finding{ID: "C01", Severity: finding.Info, Scope: finding.Server,
			Message: "TiDB keeps its own form in SHOW CREATE (a clustered index comment, utf8mb4_bin), drops CHECK, descending keys and INVISIBLE columns before the dump sees them, and takes no global read lock, so only --jobs 1 works"})
	}
	return out
}

// sslStatus reads Ssl_version of this session, which is empty when the session
// is not encrypted (or the server has no such status). Ssl_cipher is not read:
// it is negotiated with the client's TLS library, so it would make the output
// differ between runs against the same server.
func sslStatus(ctx context.Context, conn *sql.Conn) (version string, err error) {
	rows, err := conn.QueryContext(ctx, "SHOW SESSION STATUS WHERE Variable_name = 'Ssl_version'")
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name, &version); err != nil {
			return "", err
		}
	}
	return version, rows.Err()
}

// sslFinding is the check C02 for a session whose Ssl_version is version, connected with the ssl mode mode (empty means
// preferred), over a Unix socket or not.
func sslFinding(mode string, socket bool, version string) finding.Finding {
	f := finding.Finding{ID: "C02", Scope: finding.Server}
	if mode == "" {
		mode = SSLPreferred
	}
	switch {
	case version != "":
		f.Severity = finding.OK
		f.Message = fmt.Sprintf("the connection is encrypted (%s)", version)
	case mode == SSLDisabled:
		f.Severity = finding.Info
		f.Message = "ssl-mode disabled: the connection is not encrypted, as asked"
	case mode == SSLPreferred && socket:
		// preferred never tries TLS on a Unix socket, as the mysql client.
		f.Severity = finding.Info
		f.Message = "the connection is a Unix socket and is not encrypted; ssl-mode preferred does not use TLS there"
	case mode == SSLPreferred:
		f.Severity = finding.Warn
		f.Message = "the server did not use TLS, so the password and every row went in plaintext; " +
			"--ssl-mode required makes this a failure"
		f.Recommend = []string{"--ssl-mode required"}
	default:
		f.Severity = finding.Error
		f.Message = fmt.Sprintf("ssl-mode %s asks for TLS but the session is not encrypted", mode)
	}
	return f
}

// isTLSError tells whether err is a failure of the TLS handshake or of the
// check of the server's certificate, which check reports as C02 instead of
// stopping.
func isTLSError(err error) bool {
	if err == nil {
		return false
	}
	var (
		alert   tls.AlertError
		header  tls.RecordHeaderError
		verify  *tls.CertificateVerificationError
		unknown x509.UnknownAuthorityError
		host    x509.HostnameError
		invalid x509.CertificateInvalidError
	)
	switch {
	case errors.Is(err, mysql.ErrNoTLS),
		errors.As(err, &alert), errors.As(err, &header), errors.As(err, &verify),
		errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &invalid):
		return true
	}
	// The handshake reports some of its failures (a version or cipher that does
	// not match) as plain errors that start with these prefixes. Only the
	// innermost error is read, so a network error that merely quotes one is not
	// taken for a TLS failure.
	msg := innermost(err).Error()
	return strings.HasPrefix(msg, "tls: ") || strings.HasPrefix(msg, "x509: ")
}

// tlsLoweredNote warns that the TLS options for old servers weaken the
// connection.
const tlsLoweredNote = "the options lower security: TLS 1.0/1.1 are deprecated and RSA key exchange has no forward secrecy"

// tlsRaisedNote is the version note when the floor is raised to 1.3: no
// lowering option is recommended or in effect, so the message does not say
// that any option lowers security.
const tlsRaisedNote = "the minimum TLS version is 1.3 (--tls-min-version 1.3), so a server that offers only TLS 1.2 or earlier cannot connect"

// tlsPlaintextNote is the plaintext caution of a C02 error that can suggest
// --ssl-mode disabled in the message.
const tlsPlaintextNote = "the tool never falls back to plaintext by itself; --ssl-mode disabled sends the password and every row in plaintext"

// tlsRecommendation returns the one-line recommendation for a handshake
// failure that a version or cipher mismatch may cause, leaving out the options
// cfg already sets. It returns nil when nothing is left to suggest.
func tlsRecommendation(cfg Config) []string {
	// --tls-legacy-ciphers has no effect with tls-min-version 1.3 (ValidateSSL
	// refuses the pair), so suggest nothing when the floor is raised that far.
	if cfg.TLSMinVersion == "1.3" {
		return nil
	}
	var parts []string
	if cfg.TLSMinVersion == "" {
		parts = append(parts, "--tls-min-version 1.0")
	}
	if !cfg.TLSLegacyCiphers {
		parts = append(parts, "--tls-legacy-ciphers")
	}
	if len(parts) == 0 {
		return nil
	}
	return []string{strings.Join(parts, " ")}
}

// tlsOfferNote is the note of a C02 result for a handshake failure that a TLS
// version or cipher mismatch may cause. err's hint, when present, already names
// the options and --ssl-mode disabled, so the note does not repeat them.
func tlsOfferNote(cfg Config, err error) string {
	if cfg.TLSMinVersion == "1.3" {
		return tlsRaisedNote + "; " + tlsPlaintextNote
	}
	if _, ok := errors.AsType[*tlsHintError](err); ok {
		return tlsLoweredNote + "; the tool never falls back to plaintext by itself, and plaintext sends the password and every row unencrypted"
	}
	return tlsLoweredNote + "; " + tlsPlaintextNote
}

// connectFinding is the check C02 for err, the failure to connect with cfg, and
// whether it is one. Old servers (MySQL 5.5.62, 5.7.21) hang up on a handshake
// they cannot do, which arrives as io.ErrUnexpectedEOF. Something on the path
// that cuts a TLS record short looks the same, so with TLS every such error is a
// result. Other hang-ups are not: before the greeting the driver reports an
// invalid connection, and a close between TLS records is a plain io.EOF.
func connectFinding(cfg Config, err error) (finding.Finding, bool) {
	switch {
	case cfg.usesTLS() && errors.Is(err, io.ErrUnexpectedEOF):
		return hangUpFinding(cfg, err), true
	case cfg.usesTLS() && isTLSError(err) && isTLSOfferError(err):
		return tlsFailureFinding(cfg, err), true
	case isTLSError(err):
		return plaintextFailureFinding(err), true
	}
	return finding.Finding{}, false
}

// hangUpFinding is the check C02 for a connection with TLS that was cut while
// it was being set up. It does not say that TLS failed, only that it may have.
func hangUpFinding(cfg Config, err error) finding.Finding {
	return finding.Finding{ID: "C02", Severity: finding.Error, Scope: finding.Server,
		Message: fmt.Sprintf("the connection was cut while it was being set up, which a mismatch of TLS version "+
			"or cipher suites can cause: %v (%s)", err, tlsOfferNote(cfg, err)),
		Recommend: tlsRecommendation(cfg)}
}

// tlsFailureFinding is the check C02 for a connection that failed in the TLS
// handshake in a way a version or cipher mismatch may cause. It does not retry
// in plaintext.
func tlsFailureFinding(cfg Config, err error) finding.Finding {
	return finding.Finding{ID: "C02", Severity: finding.Error, Scope: finding.Server,
		Message:   fmt.Sprintf("the TLS connection failed: %v (%s)", err, tlsOfferNote(cfg, err)),
		Recommend: tlsRecommendation(cfg)}
}

// plaintextFailureFinding is the check C02 for a TLS failure that the TLS 1.0
// or legacy cipher options cannot fix, such as a certificate that did not
// verify. It keeps recommending plaintext.
func plaintextFailureFinding(err error) finding.Finding {
	return finding.Finding{ID: "C02", Severity: finding.Error, Scope: finding.Server,
		Message:   fmt.Sprintf("the TLS connection failed: %v (%s)", err, tlsPlaintextNote),
		Recommend: []string{"--ssl-mode disabled"}}
}

// databaseFinding is the check C14 for one database: the finding for err, which
// checkDatabase returned for db, and whether there is one. An error of the
// query itself is not a finding.
func databaseFinding(db string, err error) (finding.Finding, bool) {
	var ce *checkError
	if !errors.As(err, &ce) {
		return finding.Finding{}, false
	}
	return finding.Finding{ID: "C14", Severity: finding.Error, Scope: finding.Database, Object: db, Message: ce.Error()}, true
}

// databaseFindings is the check C14 for every database of dbs, in order and
// each name once: each that is a system database or is missing is an error, where
// checkDatabases stops at the first, and each that exists is ok.
func databaseFindings(ctx context.Context, conn *sql.Conn, dbs []string) ([]finding.Finding, error) {
	var out []finding.Finding
	seen := map[string]bool{}
	for _, db := range dbs {
		if seen[db] {
			continue
		}
		seen[db] = true
		err := checkDatabase(ctx, conn, db)
		if f, ok := databaseFinding(db, err); ok {
			out = append(out, f)
		} else if err == nil {
			out = append(out, finding.Finding{ID: "C14", Severity: finding.OK, Scope: finding.Database, Object: db,
				Message: fmt.Sprintf("database %q exists", db)})
		} else {
			// What was found before is kept: the dump reports the first bad name
			// before it reports a failure of the query for a later one.
			return out, err
		}
	}
	return out, nil
}

// checkError is a result of a check of the databases, as opposed to a failure of
// the query that made it.
type checkError struct{ msg string }

func (e *checkError) Error() string { return e.msg }
