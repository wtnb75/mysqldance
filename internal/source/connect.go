package source

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/extsort"
	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// Config holds connection parameters. Socket, when set, takes precedence
// over Host/Port. Empty Host means 127.0.0.1 and zero Port means 3306.
type Config struct {
	Host     string
	Port     int
	Socket   string
	User     string
	Password string
	// SSLMode is one of the SSL* constants; empty means SSLPreferred.
	SSLMode string
	// SSLCA is a PEM file of CA certificates used to verify the server.
	SSLCA string
	// TLSMinVersion is the lowest TLS version to speak: "1.0", "1.1", "1.2" or
	// "1.3". Empty means 1.2.
	TLSMinVersion string
	// TLSLegacyCiphers also offers the RSA key exchange cipher suites, which Go
	// leaves out by default and some old servers need.
	TLSLegacyCiphers bool
	// NoLock skips the global read lock that is otherwise taken when a
	// database has a non-InnoDB table; such tables are then read without
	// consistency (a warning is reported).
	NoLock bool
	// Jobs is the number of connections that read rows in parallel; 0 means 1.
	// Above 1, Open always takes the global read lock (it needs the RELOAD
	// privilege, see lockPrivilegeNote) to start all the snapshots at one point
	// in time, so it cannot be combined with NoLock.
	Jobs int
	// LockTimeout bounds how long FLUSH TABLES WITH READ LOCK may wait: it first
	// waits for running statements, and every statement that arrives behind it
	// waits as well. When it is exceeded Open fails. It is rounded up to whole
	// seconds. Zero leaves the server's lock_wait_timeout in force (no limit of
	// the tool's own); a negative value is an error.
	LockTimeout time.Duration
	// ConnectTimeout bounds making each connection (the first one, and each
	// that Jobs adds): the TCP connect, the server's greeting and the login.
	// Zero sets no limit of its own (the TCP connect is left to the operating
	// system); a negative value is an error.
	ConnectTimeout time.Duration
	// ReadTimeout bounds each wait for the server's response, so a server that
	// stops answering fails the dump instead of stalling it. It is not a limit
	// on the whole transfer, but it also covers a statement that sends nothing
	// until it is done (a large ORDER BY, the wait for the global read lock, the
	// count of a masked foreign key),
	// so a small value cuts those off. Zero means no limit; a negative value
	// is an error.
	ReadTimeout time.Duration
	// SortFile, when set, makes EachRow sort a table without a key through
	// scratch files it creates once the rows held reach about SortMemory bytes,
	// instead of holding the whole table in memory. With Jobs above 1, that many
	// tables are sorted at once.
	SortFile   extsort.NewFile
	SortMemory int64
	// LargeTableRows is the TABLE_ROWS estimate above which Tables warns about a
	// table without a key; 0 means DefaultLargeTableRows. A negative value warns
	// for every such table (a new table's estimate is 0, so tests use it).
	LargeTableRows int64
	// ExcludeTables lists tables, as DB.TABLE (split at the first dot, exact
	// names), that Tables, Defs and Triggers leave out. Open checks that each is
	// a base table of one of the databases it is given, before it takes a lock.
	// The decision to take the global read lock still counts them.
	ExcludeTables []string
	// NoDataTables lists tables, in the same form and checked in the same way as
	// ExcludeTables, that are dumped without their rows: Tables marks them
	// TableInfo.NoData, and the caller does not read their rows. A table in both
	// lists is an error. The decision to take the global read lock still counts
	// them.
	NoDataTables []string
	// Where lists conditions as DB.TABLE=CONDITION (the table split as in
	// ExcludeTables, the condition what follows the first equals sign) that limit
	// the rows read of a table: Tables sets TableInfo.Where and EachRow adds
	// WHERE (CONDITION). Open checks each table like ExcludeTables does, and runs
	// SELECT 1 FROM table WHERE (CONDITION) LIMIT 0 for it before it takes a lock.
	// A table given twice, or also in ExcludeTables or NoDataTables, is an error.
	// The condition is run as given, and no error repeats it.
	Where []string
	// Log receives how the snapshot is made: the target, the connections, the
	// lock and how long it is awaited and held (Info), and the statements that
	// take the lock and start the snapshots (Debug). Nil discards them. It never
	// gets the password.
	Log *slog.Logger
	// tlsWarned is set where the warning about a changed TLS setting was
	// already logged for this run.
	tlsWarned bool
}

// MaxJobs is the largest Config.Jobs: each job is a server connection.
const MaxJobs = 64

// DefaultLockTimeout is the LockTimeout the command line uses unless told
// otherwise.
const DefaultLockTimeout = 30 * time.Second

// DefaultConnectTimeout is the ConnectTimeout the command line uses unless
// told otherwise. There is no default ReadTimeout: it would cut off a normal
// read of a large table (see Config.ReadTimeout).
const DefaultConnectTimeout = 30 * time.Second

// maxLockWaitSeconds is the largest value of the lock_wait_timeout variable.
const maxLockWaitSeconds = 31536000

// errLockWaitTimeout is MySQL error 1205 (ER_LOCK_WAIT_TIMEOUT).
const errLockWaitTimeout = 1205

var systemDatabases = []string{"information_schema", "mysql", "performance_schema", "sys"}

func checkNotSystem(db string) error {
	for _, sys := range systemDatabases {
		if strings.EqualFold(db, sys) {
			return &checkError{fmt.Sprintf("refusing to dump system database %q", db)}
		}
	}
	return nil
}

// Open connects, starts a consistent snapshot and selects the first of dbs.
// Use switches to the others within the same snapshot. dbs must list every
// database that will be read: when any of them has a non-InnoDB table, a
// global read lock is taken before the snapshot starts and held until Close
// (unless cfg.NoLock), so those tables are consistent with the rest. With
// cfg.Jobs above 1 the lock is always taken, and kept only for that reason
// (see startParallel).
func Open(ctx context.Context, cfg Config, dbs ...string) (*Snapshot, error) {
	if cfg.Jobs < 0 || cfg.Jobs > MaxJobs {
		return nil, fmt.Errorf("option Jobs must be between 1 and %d, not %d", MaxJobs, cfg.Jobs)
	}
	if cfg.Jobs > 1 && cfg.NoLock {
		// Without the lock the snapshots of the connections start one after
		// another and would not show the same point in time.
		return nil, errors.New("option Jobs above 1 cannot be combined with option NoLock: " +
			"the snapshots of the connections could not be aligned")
	}
	if cfg.LockTimeout < 0 {
		return nil, fmt.Errorf("option LockTimeout must not be negative, not %v", cfg.LockTimeout)
	}
	if err := validateTimeouts(cfg); err != nil {
		return nil, err
	}
	if len(dbs) == 0 {
		return nil, errors.New("no database to read")
	}
	for _, db := range dbs {
		if err := checkNotSystem(db); err != nil {
			return nil, err
		}
	}
	excludeSpecs, err := checkExcludeSpecs(cfg.ExcludeTables, dbs, excludeLabel)
	if err != nil {
		return nil, err
	}
	noDataSpecs, err := checkExcludeSpecs(cfg.NoDataTables, dbs, noDataLabel)
	if err != nil {
		return nil, err
	}
	if err := checkNoOverlap(excludeSpecs, noDataSpecs); err != nil {
		return nil, err
	}
	whereSpecs, err := checkWhereSpecs(cfg.Where, dbs, excludeSpecs, noDataSpecs)
	if err != nil {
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
	sdb := sql.OpenDB(tlsHintConnector{connector, cfg})
	err = pingWithin(ctx, sdb, cfg.ConnectTimeout)
	// The names are checked before the lock, so a mistyped one never makes
	// other sessions wait.
	var excluded, noData excludeSet
	if err == nil {
		excluded, err = resolveExcludes(ctx, sdb, excludeSpecs, excludeLabel, cfg.ConnectTimeout)
	}
	if err == nil {
		noData, err = resolveExcludes(ctx, sdb, noDataSpecs, noDataLabel, cfg.ConnectTimeout)
	}
	if err == nil {
		// The same table spelled differently in the two lists (the server folds case).
		err = checkNoOverlapResolved(excluded, noData)
	}
	var where whereSet
	if err == nil {
		where, err = resolveWheres(ctx, sdb, whereSpecs, excluded, noData, cfg.ConnectTimeout)
	}
	var s *Snapshot
	if err == nil {
		s, err = start(ctx, sdb, dbs, cfg.NoLock, cfg.Jobs, cfg.LockTimeout, cfg.ConnectTimeout, lg)
	}
	if err == nil {
		// Every reader gets the settings, as with the sort ones, so that any of
		// them can run Tables (R-182).
		largeRows := largeTableRowsOrDefault(cfg.LargeTableRows)
		for _, r := range s.Readers() {
			r.sortMemory, r.sortFile = cfg.SortMemory, cfg.SortFile
			r.largeTableRows = largeRows
			r.excluded = excluded
			r.noData = noData
			r.where = where
			r.readTimeout = cfg.ReadTimeout
		}
	}
	if err != nil {
		_ = sdb.Close()
		return nil, withReadTimeoutHint(err, cfg.ReadTimeout)
	}
	return s, nil
}

// validateTimeouts fails for a negative ConnectTimeout or ReadTimeout. Open and
// Inspect both start with it.
func validateTimeouts(cfg Config) error {
	if cfg.ConnectTimeout < 0 {
		return fmt.Errorf("option ConnectTimeout must not be negative, not %v", cfg.ConnectTimeout)
	}
	if cfg.ReadTimeout < 0 {
		return fmt.Errorf("option ReadTimeout must not be negative, not %v", cfg.ReadTimeout)
	}
	return nil
}

// readTimeoutError is a connection error with the read timeout that may have
// caused it. Its type tells withReadTimeoutHint the hint is already there.
type readTimeoutError struct {
	err     error
	timeout time.Duration
}

func (e *readTimeoutError) Error() string {
	return fmt.Sprintf("%v (the server may not have answered within the read timeout of %v)", e.err, e.timeout)
}

func (e *readTimeoutError) Unwrap() error { return e.err }

// withReadTimeoutHint adds the read timeout to a connection error. The driver
// reports a read timeout only as "invalid connection", and cannot tell it from
// a connection the server dropped, hence "may" (review ledger R-134). It adds
// nothing when no read timeout is set (timeout is 0), when the error is not a
// connection error, or when the hint is already there, so the layers of one
// call can each apply it.
func withReadTimeoutHint(err error, timeout time.Duration) error {
	var rt *readTimeoutError
	if err == nil || timeout <= 0 || !errors.Is(err, mysql.ErrInvalidConn) || errors.As(err, &rt) {
		return err
	}
	return &readTimeoutError{err: err, timeout: timeout}
}

// hint is withReadTimeoutHint for the read timeout of this Snapshot. Methods
// that read from the server apply it to their error, so a failure after Open
// points at the same cause as one in Open.
func (s *Snapshot) hint(err error) error {
	return withReadTimeoutHint(err, s.readTimeout)
}

// pingWithin opens the first connection (dial, greeting and login) and gives up
// after timeout, so a server that accepts the TCP connection but never answers
// cannot hang Open even when no ReadTimeout is set. Zero means no limit. The
// pool reuses the connection, so start does not connect again.
func pingWithin(ctx context.Context, db *sql.DB, timeout time.Duration) error {
	if timeout <= 0 {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return connectTimeoutError(ctx, cctx, timeout, db.PingContext(cctx))
}

// connWithin takes a connection from the pool, dialing a new one when none is
// idle, and gives up after timeout like pingWithin, so the connections that
// --jobs adds cannot hang on a server that stopped answering. Zero means no
// limit. The deadline covers only the dial, greeting and login: the returned
// Conn is not tied to it, and later statements run under ctx.
func connWithin(ctx context.Context, db *sql.DB, timeout time.Duration) (*sql.Conn, error) {
	if timeout <= 0 {
		return db.Conn(ctx)
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := db.Conn(cctx)
	return c, connectTimeoutError(ctx, cctx, timeout, err)
}

// connectTimeoutError names the connect timeout in err when cctx, the context
// with that timeout, ran out while the parent ctx did not. It does not test
// for context.DeadlineExceeded on purpose: the driver can report a handshake
// cut off by the deadline as ErrInvalidConn instead (review ledger R-138).
func connectTimeoutError(ctx, cctx context.Context, timeout time.Duration, err error) error {
	if err != nil && cctx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("connect: no connection within the connect timeout of %v: %w", timeout, err)
	}
	return err
}

// pinSession runs the statements that pin every session setting that changes
// SHOW CREATE output, value text or row order, so the dump never depends on
// server or account defaults: max_sort_length would cut a long key short in
// ORDER BY, ANSI_QUOTES would quote identifiers with '"',
// PAD_CHAR_TO_FULL_LENGTH would pad CHAR values, NO_BACKSLASH_ESCAPES would
// change how SHOW CREATE escapes strings (schemafile relies on backslash
// escapes). s.dialect must be set.
func (s *Snapshot) pinSession(ctx context.Context) error {
	return pinSession(ctx, s.conn, s.dialect)
}

// pinSession runs the session settings of d on conn. Inspect uses it too, so a
// check reads values as the dump does.
func pinSession(ctx context.Context, conn *sql.Conn, d dialect) error {
	for _, stmt := range d.session {
		if _, err := conn.ExecContext(ctx, stmt); err != nil && !d.tolerated(stmt, err) {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	return nil
}

// detectDialect picks s.dialect from the server version. It comes before
// pinSession, because the dialect decides which session settings exist.
func (s *Snapshot) detectDialect(ctx context.Context) error {
	var version string
	if err := s.conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return err
	}
	s.version = version
	var err error
	s.dialect, err = dialectFor(version)
	return err
}

// lockGlobal runs FLUSH TABLES WITH READ LOCK on conn. It waits for running
// statements, and everything that arrives behind it waits too, so with a
// timeout above zero it gives up after that long (lock_wait_timeout, in whole
// seconds, set for this one statement) and the request leaves the queue. A
// timeout error says how to get past it; why is the caller's text. It returns
// the time the lock was taken, and reports the wait (Info `duration`) to lg.
func lockGlobal(ctx context.Context, conn *sql.Conn, timeout time.Duration, lg *slog.Logger, why string) (time.Time, error) {
	var secs int64
	if timeout > 0 {
		secs = lockWaitSeconds(timeout)
		if _, err := conn.ExecContext(ctx, "SET SESSION lock_wait_timeout = "+strconv.FormatInt(secs, 10)); err != nil {
			return time.Time{}, fmt.Errorf("SET SESSION lock_wait_timeout (%s): %w", why, err)
		}
		// Back to the server's value afterwards: the connection may go on to read.
		// The session value is only ever set here, so DEFAULT is the previous one.
		defer func() { _, _ = conn.ExecContext(ctx, "SET SESSION lock_wait_timeout = DEFAULT") }()
	}
	const stmt = "FLUSH TABLES WITH READ LOCK"
	lg.Debug("executing", "statement", stmt, "lock_wait_timeout_seconds", secs)
	begin := time.Now()
	_, err := conn.ExecContext(ctx, stmt)
	if err == nil {
		lockedAt := time.Now()
		lg.Info("global read lock acquired", "duration", lockedAt.Sub(begin))
		return lockedAt, nil
	}
	var me *mysql.MySQLError
	if timeout > 0 && errors.As(err, &me) && me.Number == errLockWaitTimeout {
		return time.Time{}, fmt.Errorf("FLUSH TABLES WITH READ LOCK did not get the lock within %d s (a running statement "+
			"did not finish; wait for it to end, or raise --lock-timeout, 0 for the server's own limit) (%s): %w",
			secs, why, err)
	}
	return time.Time{}, fmt.Errorf("FLUSH TABLES WITH READ LOCK (%s): %w", why, err)
}

// startSnapshot runs START TRANSACTION WITH CONSISTENT SNAPSHOT on conn.
func startSnapshot(ctx context.Context, conn *sql.Conn, lg *slog.Logger) error {
	const stmt = "START TRANSACTION WITH CONSISTENT SNAPSHOT"
	lg.Debug("executing", "statement", stmt)
	if _, err := conn.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("%s: %w", stmt, err)
	}
	return nil
}

// lockWaitSeconds converts d (above zero) to whole seconds, rounding up and
// capping at the largest lock_wait_timeout. It avoids d+1s, which overflows
// for durations near the Duration limit.
func lockWaitSeconds(d time.Duration) int64 {
	secs := int64(d / time.Second)
	if d%time.Second != 0 {
		secs++
	}
	return min(secs, maxLockWaitSeconds)
}

// start makes the Snapshot; lg must not be nil.
func start(ctx context.Context, sdb *sql.DB, dbs []string, noLock bool, jobs int, lockTimeout, connectTimeout time.Duration, lg *slog.Logger) (*Snapshot, error) {
	if jobs > 1 {
		return startParallel(ctx, sdb, dbs, jobs, lockTimeout, connectTimeout, lg)
	}
	conn, err := connWithin(ctx, sdb, connectTimeout)
	if err != nil {
		return nil, err
	}
	lg.Info("connected", "jobs", 1)
	s := &Snapshot{db: sdb, conn: conn, noLock: noLock, log: lg}
	if err := s.detectDialect(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := s.pinSession(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// Before the lock, so a bad name never makes other sessions wait.
	if err := checkDatabases(ctx, conn, dbs); err != nil {
		_ = conn.Close()
		return nil, err
	}

	// MVCC does not cover non-transactional tables (MyISAM and so on). When
	// there are any, hold a global read lock across the start of the snapshot
	// and the whole read, so they are from the same point in time. LOCK TABLES
	// is no option: it commits the snapshot transaction implicitly. Writes
	// elsewhere wait until Close.
	// A dialect without FLUSH TABLES WITH READ LOCK (TiDB) takes no lock and does
	// not look for non-InnoDB tables here. One that shows up anyway is not
	// silent: Tables stops on it unless --no-lock is given, then warns (R-299).
	if !noLock && !s.dialect.noGlobalLock {
		first, err := s.firstNonInnoDB(ctx, dbs)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if first != "" {
			s.lockedAt, err = lockGlobal(ctx, conn, lockTimeout, lg, fmt.Sprintf("needed because %s is not InnoDB; "+
				"it requires the RELOAD privilege (%s), or pass --no-lock to read without consistency", first, lockPrivilegeNote))
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
			s.locked = true
		}
	}
	if err := startSnapshot(ctx, conn, lg); err != nil {
		_ = conn.Close()
		return nil, err
	}
	lg.Info("consistent snapshot started", "jobs", 1, "global_lock", s.locked)

	if err := s.Use(ctx, dbs[0]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

// lockPrivilegeNote completes "requires the RELOAD privilege" in the errors of
// FLUSH TABLES WITH READ LOCK. MySQL 8.0 and later also accept the dynamic
// privilege FLUSH_TABLES; MySQL 5.7 and MariaDB cannot grant it (design doc,
// section 13.2).
const lockPrivilegeNote = "the FLUSH_TABLES privilege also works on MySQL 8.0 and later"

// startParallel opens jobs connections on one point in time (design doc,
// section 6.1): a connection of its own takes FLUSH TABLES WITH READ LOCK,
// every reader starts its consistent snapshot while the lock is held, and the
// lock is released at once when every table is InnoDB (the snapshots cover
// them) or kept until Close when one is not. The lock also blocks DDL, so the
// engine check made under it cannot race.
//
// On failure every connection is returned to the pool, so the caller's
// sdb.Close ends the sessions, the transactions and the lock.
func startParallel(ctx context.Context, sdb *sql.DB, dbs []string, jobs int, lockTimeout, connectTimeout time.Duration, lg *slog.Logger) (_ *Snapshot, err error) {
	var conns []*sql.Conn
	defer func() {
		if err != nil {
			for _, c := range conns {
				_ = c.Close()
			}
		}
	}()
	open := func() (*sql.Conn, error) {
		c, err := connWithin(ctx, sdb, connectTimeout)
		if err == nil {
			conns = append(conns, c)
		}
		return c, err
	}

	lockConn, err := open()
	if err != nil {
		return nil, err
	}
	readers := make([]*Snapshot, jobs)
	for i := range readers {
		c, err := open()
		if err != nil {
			return nil, err
		}
		readers[i] = &Snapshot{db: sdb, conn: c, log: lg}
	}
	// One more connection than jobs: the one that holds the lock.
	lg.Info("connected", "jobs", jobs, "connections", jobs+1)
	first := readers[0]
	if err := first.detectDialect(ctx); err != nil {
		return nil, err
	}
	if err := checkParallelSupported(first.dialect, jobs); err != nil {
		return nil, err
	}
	for _, r := range readers {
		r.dialect = first.dialect
		if err := r.pinSession(ctx); err != nil {
			return nil, err
		}
	}

	// Before the lock, so a bad name never makes other sessions wait.
	if err := checkDatabases(ctx, first.conn, dbs); err != nil {
		return nil, err
	}
	lockedAt, err := lockGlobal(ctx, lockConn, lockTimeout, lg, fmt.Sprintf("needed to start the snapshots of %d connections "+
		"at one point in time; it requires the RELOAD privilege (%s), or run with --jobs 1", jobs, lockPrivilegeNote))
	if err != nil {
		return nil, err
	}
	nonInnoDB, err := first.firstNonInnoDB(ctx, dbs)
	if err != nil {
		return nil, err
	}
	for _, r := range readers {
		if err := startSnapshot(ctx, r.conn, lg); err != nil {
			return nil, err
		}
	}
	// A non-InnoDB table is not covered by the snapshots, so the lock stays
	// until Close; the readers then know the tables are consistent.
	if nonInnoDB == "" {
		lg.Debug("executing", "statement", "UNLOCK TABLES")
		if _, err := lockConn.ExecContext(ctx, "UNLOCK TABLES"); err != nil {
			return nil, fmt.Errorf("UNLOCK TABLES: %w", err)
		}
		lg.Info("global read lock released", "duration", time.Since(lockedAt))
	} else {
		first.lockedAt = lockedAt
	}
	for _, r := range readers {
		r.locked = nonInnoDB != ""
	}
	lg.Info("consistent snapshot started", "jobs", jobs, "global_lock", nonInnoDB != "")

	first.others, first.lockConn = readers[1:], lockConn
	if err := first.Use(ctx, dbs[0]); err != nil {
		return nil, err
	}
	return first, nil
}

// Use makes db the database the other methods read, without leaving the
// snapshot transaction, so every database read through one Snapshot comes
// from the same point in time. On error the Snapshot still points at the
// previous database. The other readers are switched after the first one has
// accepted db (same account, same server); if one of them fails, the readers
// may point at different databases and the caller must abort (dump.Run does).
func (s *Snapshot) Use(ctx context.Context, db string) error {
	for _, r := range s.Readers() {
		if err := r.use(ctx, db); err != nil {
			return r.hint(err)
		}
	}
	return nil
}

// checkDatabase fails unless db is not a system database and exists on the
// server, with exactly this spelling (the lookup itself may be case-insensitive,
// depending on the server's collation).
func checkDatabase(ctx context.Context, conn *sql.Conn, db string) error {
	if err := checkNotSystem(db); err != nil {
		return err
	}
	var found string
	err := conn.QueryRowContext(ctx,
		"SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?", db).Scan(&found)
	if err == nil && found != db {
		err = sql.ErrNoRows
	}
	if errors.Is(err, sql.ErrNoRows) {
		return &checkError{fmt.Sprintf("database %q not found", db)}
	}
	return err
}

// checkDatabases runs the check C14 (databaseFindings) for every one of dbs and
// returns the first error, so a bad name is reported before any lock is taken
// or any data is read.
func checkDatabases(ctx context.Context, conn *sql.Conn, dbs []string) error {
	fs, err := databaseFindings(ctx, conn, dbs)
	if ferr := finding.FirstError(fs); ferr != nil {
		return ferr
	}
	return err
}

// use is Use for this connection alone.
func (s *Snapshot) use(ctx context.Context, db string) error {
	if err := checkDatabase(ctx, s.conn, db); err != nil {
		return err
	}
	// With db as the default database, SHOW CREATE VIEW leaves names in that
	// database unqualified, so the dump can be restored under another name.
	if _, err := s.conn.ExecContext(ctx, "USE "+sqlvalue.QuoteIdent(db)); err != nil {
		return err
	}
	s.name = db
	s.tableList, s.tableListed = nil, false
	return nil
}

// firstNonInnoDB describes the first base table of dbs (by database, then
// table name) that is not InnoDB, or returns "" if there is none.
func (s *Snapshot) firstNonInnoDB(ctx context.Context, dbs []string) (string, error) {
	fs, err := s.nonInnoDBTables(ctx, dbs)
	if err != nil || len(fs) == 0 {
		return "", err
	}
	return fs[0].Message, nil
}

// engineRow is a base table with its storage engine.
type engineRow struct{ schema, table, engine string }

// nonInnoDBFindings is the check C06: a finding for every table of rows whose
// engine is not InnoDB, in the order of rows. The message describes the table
// the way the lock's explanation does.
func nonInnoDBFindings(rows []engineRow) []finding.Finding {
	var out []finding.Finding
	for _, r := range rows {
		if strings.EqualFold(r.engine, "InnoDB") {
			continue
		}
		out = append(out, finding.Finding{ID: "C06", Severity: finding.Info, Scope: finding.Table, Object: r.schema + "." + r.table,
			Message: fmt.Sprintf("table %s.%s (%s)", sqlvalue.QuoteIdent(r.schema), sqlvalue.QuoteIdent(r.table), r.engine)})
	}
	return out
}

// nonInnoDBTables returns a finding for every base table of dbs, by database and
// then table name, that is not InnoDB.
func (s *Snapshot) nonInnoDBTables(ctx context.Context, dbs []string) ([]finding.Finding, error) {
	marks := strings.TrimSuffix(strings.Repeat("?,", len(dbs)), ",")
	args := make([]any, len(dbs))
	for i, db := range dbs {
		args[i] = db
	}
	rows, err := s.conn.QueryContext(ctx,
		"SELECT TABLE_SCHEMA, TABLE_NAME, ENGINE FROM information_schema.TABLES"+
			" WHERE TABLE_SCHEMA IN ("+marks+") AND TABLE_TYPE = 'BASE TABLE' AND UPPER(ENGINE) <> 'INNODB'"+
			" ORDER BY TABLE_SCHEMA, TABLE_NAME", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var found []engineRow
	for rows.Next() {
		var r engineRow
		if err := rows.Scan(&r.schema, &r.table, &r.engine); err != nil {
			return nil, err
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nonInnoDBFindings(found), nil
}

// closeTimeout bounds the ROLLBACK in Close. It is a variable for tests.
var closeTimeout = 5 * time.Second

// Close ends the snapshot transaction and closes the connection, which also
// releases the global read lock if one is held. The ROLLBACK is bounded by
// closeTimeout; closing the connection ends the transaction anyway, so a
// stalled server cannot make Close hang.
func (s *Snapshot) Close() error {
	// Not derived from a caller context: Close must still run after the
	// dump was canceled.
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	// A failed or timed-out ROLLBACK is reported like any other cleanup
	// error; the dump is not silently treated as clean (see R-022). The
	// timeout is shared by all readers.
	readers := s.Readers()
	var errs []error
	for _, r := range readers {
		_, err := r.conn.ExecContext(ctx, "ROLLBACK")
		errs = append(errs, err)
	}
	// Every connection must go back to the pool before db.Close, which closes
	// the idle ones only: that is what ends the sessions and the lock.
	for _, r := range readers {
		errs = append(errs, r.conn.Close())
	}
	if s.lockConn != nil {
		errs = append(errs, s.lockConn.Close())
	}
	// The lock ended with its connection, so this is how long it was held; logged
	// after the close on purpose, as that is when it is released (R-112).
	if !s.lockedAt.IsZero() {
		s.log.Info("global read lock released", "duration", time.Since(s.lockedAt))
		s.lockedAt = time.Time{}
	}
	return errors.Join(append(errs, s.db.Close())...)
}

// driverConfig builds the driver's configuration for cfg, and the logger Open
// uses (cfg.Log, or one that discards, with where the connection goes added). The
// driver's own messages go to that logger too (mc.Logger, B-117).
func driverConfig(cfg Config) (*mysql.Config, *slog.Logger, error) {
	mc := mysql.NewConfig()
	mc.User = cfg.User
	mc.Passwd = cfg.Password
	host := cfg.Host
	// Only where the connection goes: never the password or the DSN.
	var target []any
	if cfg.Socket != "" {
		mc.Net, mc.Addr = "unix", cfg.Socket
		target = []any{"socket", cfg.Socket}
	} else {
		port := cfg.Port
		if host == "" {
			host = "127.0.0.1"
		}
		if port == 0 {
			port = 3306
		}
		mc.Net, mc.Addr = "tcp", net.JoinHostPort(host, strconv.Itoa(port))
		target = []any{"host", host, "port", port}
	}
	lg := cfg.Log
	if lg == nil {
		lg = slog.New(slog.DiscardHandler)
	}
	lg = lg.With(target...)
	mc.Logger = newDriverLogger(lg, cfg.Password)
	// A bad ssl setting must fail here, as the first thing Run does, so it
	// aborts before the output directory is created or any file is deleted
	// or written.
	var err error
	if mc.TLS, mc.AllowFallbackToPlaintext, err = tlsConfig(cfg, host); err != nil {
		return nil, nil, err
	}
	// Open and Inspect build the configuration once, so this is logged once. C11
	// of check builds it again for each database and sets tlsWarned.
	if cfg.tlsChanged() && !cfg.tlsWarned {
		lg.Warn(tlsChangedWarning)
	}
	// Interpolate parameters client-side so no statement is ever prepared:
	// everything, including rows, travels over the text protocol. ParseTime
	// stays false so temporal values arrive as the server's text.
	mc.InterpolateParams = true
	mc.Timeout, mc.ReadTimeout = cfg.ConnectTimeout, cfg.ReadTimeout
	return mc, lg, nil
}
