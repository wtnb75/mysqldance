// Command mysqldance dumps MySQL databases into deterministic SQL files.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mysqldance/internal/datafile"
	"mysqldance/internal/dump"
	"mysqldance/internal/gitgen"
	"mysqldance/internal/latin1"
	"mysqldance/internal/mask"
	"mysqldance/internal/source"
	"mysqldance/internal/writer"
)

// version and commit are set at build time by goreleaser through
// -ldflags "-X main.version=... -X main.commit=...". Left at the defaults,
// --version falls back to the build info the Go toolchain recorded (see
// resolveBuildInfo).
var (
	version = defaultVersion
	commit  = defaultCommit
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// readPasswordFile reads the file and warns when group or others can read it.
func readPasswordFile(path string, logger *slog.Logger) ([]byte, error) {
	b, warn, err := readFileChecked(path, "password file")
	if warn != "" {
		logger.Warn(warn)
	}
	return b, err
}

// The values of --definer: what to do with the DEFINER clause.
const (
	definerStrip = "strip"
	definerKeep  = "keep"
)

// The values of --sql-security: what to do with SQL SECURITY of views and
// routines.
const (
	sqlSecurityKeep    = "keep"
	sqlSecurityInvoker = "invoker"
)

// The values of --compress: how each output file is written.
const (
	compressNone = "none"
	compressGzip = "gzip"
)

// The values of --archive: how the output files are put together.
const (
	archiveNone = "none"
	archiveTar  = "tar"
)

// The values of --target: the DBMS the output is written for.
const (
	targetMySQL       = "mysql"
	targetSQLite      = "sqlite"
	targetPostgres    = "postgres"
	targetCockroachDB = "cockroachdb"
	targetD1          = "d1"
)

// The values of --format: the file format of the output.
const (
	formatSQL   = "sql"
	formatJSONL = "jsonl"
)

// validFormat tells whether format is a value of --format.
func validFormat(format string) bool { return format == formatSQL || format == formatJSONL }

// validTarget tells whether target is a value of --target.
func validTarget(target string) bool {
	return target == targetMySQL || target == targetSQLite || target == targetPostgres || target == targetCockroachDB || target == targetD1
}

// targetUsage is the message for a wrong --target, the same for the dump and for
// check.
func targetUsage(target string) string {
	return fmt.Sprintf("--target must be %s, %s, %s, %s or %s, not %q", targetMySQL, targetSQLite, targetPostgres, targetCockroachDB, targetD1, target)
}

// The values of --progress.
const (
	progressAuto = "auto"
	progressBar  = "bar"
	progressLog  = "log"
	progressNone = "none"
)

// errUsage marks errors already reported by the flag package.
var errUsage = errors.New("usage error")

// errVersion reports that --version was given and nothing else must run.
var errVersion = errors.New("version requested")

// run executes the command and returns the process exit code.
func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	// Only an exact first argument is a subcommand; anything else is the dump.
	if len(args) > 0 && args[0] == subcommandScanK {
		return runScanK(args[1:], getenv, stdout, stderr)
	}
	if len(args) > 0 && args[0] == subcommandScan {
		return runScan(args[1:], getenv, stdout, stderr)
	}
	if len(args) > 0 && args[0] == subcommandCheck {
		return runCheck(args[1:], getenv, stdout, stderr)
	}
	if len(args) > 0 && args[0] == subcommandMaskPreview {
		return runMaskPreview(args[1:], getenv, stdout, stderr)
	}
	if len(args) > 0 && args[0] == subcommandMaskValue {
		return runMaskValue(args[1:], getenv, stdout, stderr)
	}
	var sumCfg summaryConfig
	opt, err := parseArgsInto(args, getenv, stderr, &sumCfg)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if errors.Is(err, errVersion) {
		v, c := buildVersion()
		_, _ = fmt.Fprintf(stdout, "mysqldance %s (commit %s)\n", v, c)
		return 0
	}
	if err != nil {
		if !errors.Is(err, errUsage) {
			_, _ = fmt.Fprintf(stderr, "mysqldance: %v\n", err)
		}
		return 1
	}
	ctx, stop := notifyContext(context.Background())
	defer stop()
	// Without --summary Options.Summary stays nil: nothing is compared and
	// nothing is written to standard output.
	var sumOut *summaryOut
	if sumCfg.enabled {
		sumOut = &summaryOut{w: stdout, format: sumCfg.format}
		opt.Summary = sumOut.print
	}
	if sumOut != nil {
		// A write to a pipe whose reader has gone would kill the process with
		// SIGPIPE, before the dump is judged. Caught, it is an error of the write,
		// which summaryOut keeps and finishRun reports. Notify, not Ignore: an
		// ignored signal stays ignored in the git processes this run starts.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	}
	return finishRun(opt.Log, dump.Run(ctx, opt), sumOut)
}

// finishRun logs the result of dump.Run and returns the exit code. A summary
// that could not be written is reported on every path that called the callback,
// including a Run that failed after it (--strict-rules, the git step).
func finishRun(log *slog.Logger, runErr error, s *summaryOut) int {
	if runErr != nil {
		logRunError(log, runErr)
		summaryExit(log, s)
		return 1
	}
	return summaryExit(log, s)
}

// logRunError reports the error of dump.Run through the logger, so --log-format
// and --log-level apply. A rule that matched no row under --strict-rules comes
// after the dump was put in place (the "dump finished" record), so it is not
// called a failed dump.
func logRunError(log *slog.Logger, err error) {
	if errors.Is(err, dump.ErrUnusedRules) {
		log.Error("masking rule matched no row", "dump", "complete and in place", "error", err)
		return
	}
	if errors.Is(err, dump.ErrGitPreflight) {
		// Nothing was read or written: the git settings were refused up front.
		log.Error("git preflight failed", "error", err)
		return
	}
	if errors.Is(err, dump.ErrGeneration) {
		// The files are in place; only the git step failed, and a re-run records it.
		log.Error("git generation failed", "dump", "complete and in place", "error", err)
		return
	}
	log.Error("dump failed", "error", err)
}

// notifyContext returns a context canceled by Ctrl-C (SIGINT) or SIGTERM, the
// signal sent by docker stop and kill, so both take the same cleanup path.
// Once the first signal has canceled the context, the signals go back to
// their default action, so a second one terminates the process even if the
// cleanup is stuck.
func notifyContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

// newLogger returns a logger that writes to w (standard error), so that
// standard output stays free of anything but --version and --summary.
func newLogger(w io.Writer, level, format string) (*slog.Logger, error) {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "info":
		lv = slog.LevelInfo
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		return nil, fmt.Errorf("--log-level must be debug, info, warn or error, not %q", level)
	}
	h := &slog.HandlerOptions{Level: lv}
	switch format {
	case "text":
		return slog.New(slog.NewTextHandler(w, h)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(w, h)), nil
	}
	return nil, fmt.Errorf("--log-format must be text or json, not %q", format)
}

// parseMode parses an octal permission such as "0640". An empty s means the
// default (0). Only the nine permission bits are accepted, and the owner must
// have at least the bits in ownerNeeds (a directory must stay usable by the
// tool, a file readable by its owner).
func parseMode(s string, ownerNeeds os.FileMode) (os.FileMode, error) {
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil || v > 0o777 {
		return 0, fmt.Errorf("%q is not an octal permission between 0 and 0777", s)
	}
	m := os.FileMode(v)
	if m&ownerNeeds != ownerNeeds {
		return 0, fmt.Errorf("%q must give the owner at least %04o", s, ownerNeeds)
	}
	return m, nil
}

// minSortMemory is the smallest --sort-memory: a smaller one would write a
// scratch file for a few hundred rows.
const minSortMemory = 1 << 20

// parseSize parses a size in bytes: digits, optionally followed by a binary
// unit (K, KB or KiB for 1024 bytes, then M and G likewise), in any case.
func parseSize(s string) (int64, error) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("%q is not a size such as 64MiB", s)
	}
	n, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is too large", s)
	}
	var mult int64
	switch strings.ToLower(s[i:]) {
	case "", "b":
		mult = 1
	case "k", "kb", "kib":
		mult = 1 << 10
	case "m", "mb", "mib":
		mult = 1 << 20
	case "g", "gb", "gib":
		mult = 1 << 30
	default:
		return 0, fmt.Errorf("%q has an unknown unit (use KiB, MiB or GiB)", s)
	}
	if n > math.MaxInt64/mult {
		return 0, fmt.Errorf("%q is too large", s)
	}
	return n * mult, nil
}

// stringList is a flag that may be given more than once; the values keep the
// order given.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// The usage errors of --jobs, which check gives in the same words.
const (
	jobsRangeUsage  = "--jobs must be between 1 and %d"
	jobsNoLockUsage = "--jobs above 1 cannot be combined with --no-lock: the lock is what makes " +
		"the connections show the same point in time"
)

// parseArgs parses the command line into dump options without connecting.
func parseArgs(args []string, getenv func(string) string) (dump.Options, error) {
	return parseArgsTo(args, getenv, io.Discard)
}

func parseArgsTo(args []string, getenv func(string) string, stderr io.Writer) (dump.Options, error) {
	return parseArgsInto(args, getenv, stderr, &summaryConfig{})
}

// parseArgsInto is parseArgsTo that also reports in sum whether --summary was
// given. Options.Summary stays unset: run owns standard output and sets it.
func parseArgsInto(args []string, getenv func(string) string, stderr io.Writer, sum *summaryConfig) (dump.Options, error) {
	fs := flag.NewFlagSet("mysqldance", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `usage: mysqldance [flags] -o DIR DB [DB...]

Flags and database names may be mixed; after "--" every argument is a database
name, even one that starts with "-".
The password is read from --password-file, else from MYSQL_PWD, else from the
password of --defaults-file.
Subcommand: mysqldance scan-k --help (measure k-anonymity of the columns marked
quasi in the rule file), mysqldance scan --help (report where the values match
rules for sensitive data), mysqldance check --help (report what a dump of the
server would run into, without dumping), mysqldance mask-preview --help (show
what the rules do to the first rows of a table, on the screen only),
mysqldance mask-value --help (mask the values read from standard input with the
rule of a column). They count only as the first argument.

  -h, --host HOST            server host (default 127.0.0.1)
  -P, --port PORT            server port (default 3306)
  -u, --user USER            user name
      --socket PATH          Unix socket (overrides host and port)
      --password-file FILE   file holding the password
      --defaults-file FILE   MySQL option file: host, port, user, password and
                             socket of the groups [client] and [mysqldance]. A
                             flag on the command line wins. ~/.my.cnf is not
                             read unless named here
      --ssl-mode MODE        disabled, preferred, required, verify-ca or
                             verify-identity (default preferred)
      --ssl-ca FILE          PEM file of CA certificates to verify the server
                             (with required, verify-ca or verify-identity)
      --tls-min-version V    lowest TLS version: 1.0, 1.1, 1.2 or 1.3 (default
                             1.2). 1.0 and 1.1 are deprecated; see the README.
                             Only with a mode that uses TLS
      --tls-legacy-ciphers   also offer the RSA key exchange cipher suites some
                             old servers need (no forward secrecy; see the
                             README). Only with a mode that uses TLS
  -o, --output DIR           output directory (required). With --archive tar, the
                             path of the archive file
      --target DBMS          mysql, sqlite, postgres, cockroachdb or d1: the
                             DBMS the files are written for (default mysql).
                             sqlite, postgres and cockroachdb write tables,
                             indexes, data and the views that convert; d1
                             writes one <db>.d1.sql for Cloudflare D1; see the
                             README
      --format FORMAT        sql (default) or jsonl: the format of the output.
                             sql writes the SQL files of --target; jsonl writes
                             <db>.00-schema.json and <db>.10-data.<table>.jsonl
                             (JSON Lines; see the README). With jsonl, --target,
                             --compress gzip, --archive tar, --summary, the
                             masking flags, --rows-per-insert, --max-insert-bytes,
                             --no-transaction and --replace-unmappable are usage
                             errors; --rows-per-file and --git-commit work
      --no-transaction       with --target mysql, do not put START TRANSACTION
                             and COMMIT around the INSERT statements of a data
                             file. By default each file restores as one
                             transaction. An error with --target sqlite,
                             postgres, cockroachdb or d1, and with --format
                             jsonl
      --definer MODE         strip (default) or keep. strip removes the DEFINER
                             clause of views, triggers, routines and events, so
                             they belong to the user who restores; keep writes
                             it as the server returned it, and the restore
                             fails (error 1449) unless that user exists. No
                             effect with --target sqlite, postgres, cockroachdb
                             or d1, or with --format jsonl
      --sql-security MODE    keep (default) or invoker. keep writes SQL SECURITY
                             of views and routines as the server returned it;
                             invoker makes them SQL SECURITY INVOKER, so they
                             run with the privileges of the caller, not of the
                             definer. It changes what a view shows and what a
                             routine may do. No effect with --target sqlite,
                             postgres, cockroachdb or d1, or with --format jsonl
      --pg-schema DB=SCHEMA  with --target postgres or cockroachdb, name the
                             schema a database becomes (default: the database's
                             own name). For a database whose name starts with
                             pg_, which PostgreSQL reserves. Repeatable; SCHEMA
                             is at most 63 bytes and does not start with pg_.
                             File names keep the database name
      --replace-unmappable   with --target sqlite, postgres, cockroachdb or d1,
                             write a value that has bytes its character set has
                             no character for
                             (cp932, sjis, ujis, gbk, big5 and others) as the "?"
                             the server returns, with a warning per column,
                             instead of stopping. No effect with --target mysql,
                             which writes those bytes as hex literals. An error
                             with --format jsonl
      --latin1-as SPEC=ENC   read a column declared latin1 whose bytes hold text
                             in ENC (utf8, cp932 or eucjp) as its bytes, decode
                             them, and write the UTF-8 text they are. SPEC is
                             DB.TABLE.COLUMN with each part possibly * (*.*.* is
                             every latin1 column); repeatable; ENC is what
                             follows the last =. A column that does not match,
                             is not latin1, or is named with two different ENC,
                             is an error, and so is a value ENC cannot decode.
                             With --target mysql the column is also declared
                             utf8mb4 in the schema (MySQL 8.0 and 8.4 only); see
                             the README
      --latin1-as-utf8 DB.TABLE.COLUMN
                             the alias of --latin1-as SPEC=utf8: read a column
                             declared latin1 whose bytes are really UTF-8 as its
                             bytes, and write them as the UTF-8 text they are.
                             Each part may be *; repeatable. A column that does
                             not match, or is not latin1, is an error, and so is
                             a value that is not valid UTF-8
      --case-safe-names      also escape the upper-case letters of database and
                             table names in file names (A -> %41), so names that
                             differ only in case, such as Users and users, do not
                             collide. Changes the file names that have an
                             upper-case letter in them
      --rows-per-insert N    average rows per INSERT statement (default 1000)
      --max-insert-bytes N   size cap of one INSERT statement (default 1048576).
                             With --target d1 the statement is cut before the
                             row that would reach the limit, and the limit is
                             the smaller of N and D1's 100,000 bytes
      --rows-per-file N      split a table into files of N rows on average,
                             named TABLE.0001.sql, ... (TABLE.0001.jsonl with
                             --format jsonl; default 0 = no split; an error
                             with --target d1)
      --compress METHOD      none (default) or gzip: write every file as
                             FILE.sql.gz. Cannot be combined with --git-commit;
                             see the README
      --archive FORMAT       none (default) or tar: write the output as one tar
                             file at the path of -o, replaced by one rename.
                             Cannot be combined with --compress gzip,
                             --git-commit or --summary; see the README
      --file-mode MODE       exact octal permission of the output files, e.g.
                             0640 (default 0666 filtered by the umask)
      --dir-mode MODE        exact octal permission of the output directory
                             when it is created, e.g. 0750 (default 0755
                             filtered by the umask; an existing one is kept)
      --exclude-table DB.TABLE
                             leave a table out of the output: its schema, data
                             and triggers. Repeatable; exact names, split at the
                             first dot. It must be a base table of a database to
                             dump
      --no-data-table DB.TABLE
                             dump a table's schema and triggers but no rows: its
                             data file is the same as that of an empty table, and
                             its rows are not read. Repeatable; same form and
                             checks as --exclude-table, which it cannot be
                             combined with for one table. A --mask-rules rule
                             for the table is an error
      --where DB.TABLE=COND  dump only the rows of a table for which the SQL
                             condition COND holds (SELECT ... WHERE (COND)).
                             Repeatable, one per table; the table is split at
                             the first dot and the condition starts after the
                             first =. The condition is checked on the server
                             before the output is touched and run as given.
                             It cannot be combined with --exclude-table or
                             --no-data-table for one table. Foreign keys are
                             not kept consistent; see the README
      --no-lock              do not take FLUSH TABLES WITH READ LOCK when a
                             table is not InnoDB (warn instead)
      --lock-timeout DUR     give up when FLUSH TABLES WITH READ LOCK has not
                             got the lock after DUR, e.g. 30s or 2m (default
                             30s; 0 = the server's own lock_wait_timeout)
      --connect-timeout DUR  give up when the server cannot be reached within DUR
                             (default 30s; 0 = the operating system's own limit)
      --read-timeout DUR     give up when the server has not answered for DUR
                             (default 0 = no limit). It also covers a statement
                             that sends nothing until it is done, such as the
                             wait for the lock (see --lock-timeout) or a sort of
                             a large table, so keep it generous
  -j, --jobs N               read N tables in parallel on N connections that
                             show the same point in time (default 1). Above 1
                             the lock is always taken, so the RELOAD privilege
                             (on MySQL 8.0 and later, FLUSH_TABLES also works)
                             is needed, and --no-lock cannot be used
      --sort-memory SIZE     about how much memory a table without a key may use
                             while it is sorted, e.g. 64MiB or 1GiB (default
                             64MiB, at least 1MiB); past that the sort goes
                             through temporary files in the output directory (with
                             --archive tar, next to the archive). With --jobs N,
                             N tables are sorted at once
      --progress MODE        how to show the progress while the tables are read:
                             bar (one line redrawn with \r, 4 times a second),
                             log ("dump progress" records), none, or auto
                             (default: bar when standard error is a terminal,
                             else log). bar also works when it is not a
                             terminal; the line then holds \r characters
      --progress-interval DUR
                             log a "dump progress" record (rows, bytes, speed,
                             estimated remaining time) every DUR while the
                             tables are read, e.g. 30s or 1m (default 10s;
                             0 = none). It applies to --progress log only
      --mask-rules FILE      YAML file of rules that transform column values as
                             they are read, so the output holds only the
                             transformed rows (transforms: fixed, nullify,
                             keep, hash_keep_shape). Checked against the
                             databases before the
                             output directory is touched; see the README
      --strict-columns       make a column with no rule an error: every output
                             column needs a rule (use: keep if it needs no
                             masking) or a DB.TABLE.* rule of keep for its
                             table. Needs --mask-rules
      --strict-rules         exit with code 1, after the dump is complete and in
                             place, if a rule was applied to no value in any row of a
                             table that has rows (a misspelled path, or a column that is NULL in every row).
                             The rows each rule was applied to are logged either way.
                             Needs --mask-rules
      --salt-file FILE       file holding the salt for the transforms that need
                             one (hash_keep_shape; at least 16 bytes; group and others must not
                             be able to read or write it), else MYSQLDANCE_SALT.
                             Without --mask-rules it is for the @mask: tags of
                             column comments. Checked whenever it is given
      --mask-context NAME    derive the salt of this run from the salt and NAME
                             (1 to 64 of A-Z a-z 0-9 _ -), so that each
                             environment gets values of its own from one salt;
                             a rule without a domain then gives each column its
                             own values. NAME is not a secret
      --git-commit           after the dump is in place, record it as the day's
                             generation (UTC): the branch daily/YYYY-MM-DD of
                             the git repository in the output directory, which
                             is made if missing. The directory must be the top
                             of a repository of its own, kept for this tool
      --git-path FILE        absolute path of the git executable to use for
                             every git command (default: git from PATH). Its
                             path and version are logged. Needs --git-commit
      --git-message TEXT     commit message of the generation (default
                             "mysqldance: dump DB..."). Needs --git-commit
      --git-push             push the generations the remote lacks. Needs
                             --git-commit
      --git-remote NAME      remote that --git-push sends to (default origin).
                             Needs --git-push
      --no-git-gc-aggressive
                             after each generation run "git gc --prune=now"
                             without --aggressive: faster and uses less memory
                             (measured 0.9-6.3 s and at most 380 MiB, against
                             15-121 s and up to 2.7 GiB), but the pack can be up
                             to 2.6 times larger (see "Cost of gc" in the
                             README). Needs --git-commit
      --keep-daily N         keep the N newest daily branches and delete the
                             older ones (1 or more; today's counts). With
                             --git-push, those deleted in this run are deleted
                             from the remote too. Needs --git-commit
      --keep-weekly M        also keep one generation for each ISO week: the
                             branch weekly/YYYY-Www, the last dump of the week.
                             Keeps the M newest and deletes the older ones (1 or
                             more; this week counts). With --git-push, weekly
                             branches are sent with force and those deleted in
                             this run are deleted from the remote too. Needs
                             --git-commit
      --summary              after the dump is in place, print on standard output
                             how it differs from the files it replaced: one
                             line of totals, then a line for each unit (schema,
                             a table's data, ...) that changed. The earlier
                             files are read, which costs time. The exit code
                             does not depend on the differences
      --summary-format FORMAT
                             table (default) or json (JSON Lines: a line for each
                             unit, then a total). Needs --summary
      --log-level LEVEL      debug, info, warn or error (default info). Logs go
                             to standard error
      --log-format FORMAT    text or json (default text)
      --version              print the version and commit, then exit
`)
	}

	var excludeTables, noDataTables, whereSpecs, pgSchemas, latin1As, latin1AsUTF8 stringList
	var (
		host, user, socket, passwordFile, defaultsFile, output string
		sslMode, sslCA, target, definer                        string
		tlsMinVersion                                          string
		tlsLegacyCiphers                                       bool
		sqlSecurity                                            string
		maskRules, saltFile, maskContext                       string
		logLevel, logFormat                                    string
		noLock, showVersion, caseSafeNames                     bool
		strictColumns, strictRules, replaceUnmappable          bool
		gitCommit, gitPush                                     bool
		noGitGCAggressive                                      bool
		noTransaction                                          bool
		gitMessage, gitRemote, gitPath                         string
		fileMode, dirMode                                      string
		sortMemory                                             string
		port, jobs, keepDaily, keepWeekly                      int
		rowsPerInsert, rowsPerFile                             uint64
		maxInsertBytes                                         int
		lockTimeout                                            time.Duration
		connectTimeout, readTimeout                            time.Duration
		progressInterval                                       time.Duration
		progressMode                                           string
		summaryOn                                              bool
		summaryFormat                                          string
		compress, archive                                      string
		format                                                 string
	)
	fs.StringVar(&host, "h", "127.0.0.1", "")
	fs.StringVar(&host, "host", "127.0.0.1", "")
	fs.IntVar(&port, "P", 3306, "")
	fs.IntVar(&port, "port", 3306, "")
	fs.StringVar(&user, "u", "", "")
	fs.StringVar(&user, "user", "", "")
	fs.StringVar(&socket, "socket", "", "")
	fs.StringVar(&passwordFile, "password-file", "", "")
	fs.StringVar(&defaultsFile, "defaults-file", "", "")
	fs.StringVar(&sslMode, "ssl-mode", source.SSLPreferred, "")
	fs.StringVar(&sslCA, "ssl-ca", "", "")
	// The default is empty, not 1.2, so that a value given with a mode that does
	// not use TLS can be refused.
	fs.StringVar(&tlsMinVersion, "tls-min-version", "", "")
	fs.BoolVar(&tlsLegacyCiphers, "tls-legacy-ciphers", false, "")
	fs.StringVar(&output, "o", "", "")
	fs.StringVar(&output, "output", "", "")
	fs.StringVar(&target, "target", targetMySQL, "")
	fs.StringVar(&format, "format", formatSQL, "")
	fs.BoolVar(&noTransaction, "no-transaction", false, "")
	fs.StringVar(&definer, "definer", definerStrip, "")
	fs.StringVar(&sqlSecurity, "sql-security", sqlSecurityKeep, "")
	fs.BoolVar(&caseSafeNames, "case-safe-names", false, "")
	fs.StringVar(&compress, "compress", compressNone, "")
	fs.StringVar(&archive, "archive", archiveNone, "")
	fs.Uint64Var(&rowsPerInsert, "rows-per-insert", 1000, "")
	fs.IntVar(&maxInsertBytes, "max-insert-bytes", 1048576, "")
	fs.Uint64Var(&rowsPerFile, "rows-per-file", 0, "")
	fs.BoolVar(&noLock, "no-lock", false, "")
	// A limit by default is intended (B-057): an unbounded wait for the lock
	// stalls every statement queued behind it. It applies only when a lock is taken.
	fs.DurationVar(&lockTimeout, "lock-timeout", source.DefaultLockTimeout, "")
	fs.DurationVar(&connectTimeout, "connect-timeout", source.DefaultConnectTimeout, "")
	// No limit by default: a read timeout would cut off the normal read of a
	// large table (it also covers statements that send nothing until done). It is
	// deliberately not checked against --lock-timeout: the README says to keep it higher.
	fs.DurationVar(&readTimeout, "read-timeout", 0, "")
	fs.DurationVar(&progressInterval, "progress-interval", dump.DefaultProgressInterval, "")
	fs.StringVar(&progressMode, "progress", progressAuto, "")
	fs.IntVar(&jobs, "j", 1, "")
	fs.IntVar(&jobs, "jobs", 1, "")
	fs.StringVar(&maskRules, "mask-rules", "", "")
	fs.StringVar(&saltFile, "salt-file", "", "")
	fs.StringVar(&maskContext, "mask-context", "", "")
	fs.BoolVar(&strictColumns, "strict-columns", false, "")
	fs.BoolVar(&strictRules, "strict-rules", false, "")
	fs.BoolVar(&gitCommit, "git-commit", false, "")
	fs.StringVar(&gitMessage, "git-message", "", "")
	fs.BoolVar(&gitPush, "git-push", false, "")
	fs.StringVar(&gitPath, "git-path", "", "")
	fs.StringVar(&gitRemote, "git-remote", "", "")
	fs.BoolVar(&noGitGCAggressive, "no-git-gc-aggressive", false, "")
	fs.IntVar(&keepDaily, "keep-daily", 0, "")
	fs.IntVar(&keepWeekly, "keep-weekly", 0, "")
	fs.StringVar(&logLevel, "log-level", "info", "")
	fs.StringVar(&logFormat, "log-format", "text", "")
	fs.BoolVar(&showVersion, "version", false, "")
	fs.BoolVar(&summaryOn, "summary", false, "")
	fs.StringVar(&summaryFormat, "summary-format", summaryTable, "")
	fs.StringVar(&fileMode, "file-mode", "", "")
	fs.StringVar(&dirMode, "dir-mode", "", "")
	fs.StringVar(&sortMemory, "sort-memory", "", "")
	fs.Var(&excludeTables, "exclude-table", "")
	fs.Var(&noDataTables, "no-data-table", "")
	fs.Var(&whereSpecs, "where", "")
	fs.Var(&pgSchemas, "pg-schema", "")
	fs.BoolVar(&replaceUnmappable, "replace-unmappable", false, "")
	fs.Var(&latin1As, "latin1-as", "")
	fs.Var(&latin1AsUTF8, "latin1-as-utf8", "")

	dbs, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return dump.Options{}, err
		}
		return dump.Options{}, errUsage
	}
	if showVersion {
		return dump.Options{}, errVersion
	}
	// The option file fills what the command line left out, before the values are
	// checked, so a wrong value in the file is refused like one on the command line.
	defaults, err := applyDefaultsFile(fs, defaultsFile, connTargets{host: &host, port: &port, user: &user, socket: &socket})
	if err != nil {
		return dump.Options{}, err
	}
	// 0 is a value the user can give, and an invalid one, so "not given" is told
	// from it by visiting the flags that were set.
	keepDailyGiven, keepWeeklyGiven, summaryFormatGiven := false, false, false
	// An empty --git-path is not "unset": it is not an absolute path, and falling
	// back to PATH would run a git the user did not mean.
	gitPathGiven := false
	// --target and the flags below cannot be combined with --format jsonl: even
	// a value that changes nothing is refused when the flag was given.
	targetGiven, rowsPerInsertGiven, maxInsertBytesGiven, maskContextGiven := false, false, false, false
	fs.Visit(func(f *flag.Flag) {
		keepDailyGiven = keepDailyGiven || f.Name == "keep-daily"
		keepWeeklyGiven = keepWeeklyGiven || f.Name == "keep-weekly"
		summaryFormatGiven = summaryFormatGiven || f.Name == "summary-format"
		gitPathGiven = gitPathGiven || f.Name == "git-path"
		targetGiven = targetGiven || f.Name == "target"
		rowsPerInsertGiven = rowsPerInsertGiven || f.Name == "rows-per-insert"
		maxInsertBytesGiven = maxInsertBytesGiven || f.Name == "max-insert-bytes"
		maskContextGiven = maskContextGiven || f.Name == "mask-context"
	})
	usage := func(format string, a ...any) (dump.Options, error) {
		_, _ = fmt.Fprintf(stderr, "mysqldance: "+format+"\n", a...)
		fs.Usage()
		return dump.Options{}, errUsage
	}
	switch {
	case output == "":
		return usage("-o/--output is required")
	case !validFormat(format):
		return usage("--format must be %s or %s, not %q", formatSQL, formatJSONL, format)
	case !validTarget(target):
		return usage("%s", targetUsage(target))
	case format == formatJSONL && targetGiven:
		return usage("--target cannot be combined with --format %s", formatJSONL)
	case definer != definerStrip && definer != definerKeep:
		return usage("--definer must be %s or %s, not %q", definerStrip, definerKeep, definer)
	case sqlSecurity != sqlSecurityKeep && sqlSecurity != sqlSecurityInvoker:
		return usage("--sql-security must be %s or %s, not %q", sqlSecurityKeep, sqlSecurityInvoker, sqlSecurity)
	case len(dbs) == 0:
		return usage("at least one database name is required")
	case compress != compressNone && compress != compressGzip:
		return usage("--compress must be %s or %s, not %q", compressNone, compressGzip, compress)
	case compress == compressGzip && gitCommit:
		// git cannot delta compressed files (design 19.5).
		return usage("--compress gzip cannot be combined with --git-commit")
	case archive != archiveNone && archive != archiveTar:
		return usage("--archive must be %s or %s, not %q", archiveNone, archiveTar, archive)
	case archive == archiveTar && gitCommit:
		return usage("--archive tar cannot be combined with --git-commit")
	case archive == archiveTar && compress == compressGzip:
		return usage("--archive tar cannot be combined with --compress gzip")
	case archive == archiveTar && summaryOn:
		return usage("--archive tar cannot be combined with --summary")
	case format == formatJSONL && compress == compressGzip:
		return usage("--format %s cannot be combined with --compress %s", formatJSONL, compressGzip)
	case format == formatJSONL && archive == archiveTar:
		return usage("--format %s cannot be combined with --archive %s", formatJSONL, archiveTar)
	case format == formatJSONL && summaryOn:
		return usage("--format %s cannot be combined with --summary", formatJSONL)
	case format == formatJSONL && maskRules != "":
		return usage("--format %s cannot be combined with --mask-rules", formatJSONL)
	case format == formatJSONL && saltFile != "":
		return usage("--format %s cannot be combined with --salt-file", formatJSONL)
	case format == formatJSONL && maskContextGiven:
		return usage("--format %s cannot be combined with --mask-context", formatJSONL)
	case format == formatJSONL && rowsPerInsertGiven:
		return usage("--format %s cannot be combined with --rows-per-insert", formatJSONL)
	case format == formatJSONL && maxInsertBytesGiven:
		return usage("--format %s cannot be combined with --max-insert-bytes", formatJSONL)
	case format == formatJSONL && noTransaction:
		return usage("--format %s cannot be combined with --no-transaction", formatJSONL)
	case format == formatJSONL && replaceUnmappable:
		return usage("--format %s cannot be combined with --replace-unmappable", formatJSONL)
	case strictColumns && maskRules == "":
		// Without rules every column would be undecided; asking for the check
		// with nothing to check is a mistake, not a request to refuse the dump.
		return usage("--strict-columns needs --mask-rules")
	case strictRules && maskRules == "":
		return usage("--strict-rules needs --mask-rules")
	case gitPush && !gitCommit:
		return usage("--git-push needs --git-commit")
	case gitMessage != "" && !gitCommit:
		return usage("--git-message needs --git-commit")
	case gitPathGiven && !gitCommit:
		return usage("--git-path needs --git-commit")
	case gitPathGiven && !filepath.IsAbs(gitPath):
		return usage("--git-path must be an absolute path, not %q", gitPath)
	case gitRemote != "" && !gitPush:
		return usage("--git-remote needs --git-push")
	case noGitGCAggressive && !gitCommit:
		return usage("--no-git-gc-aggressive needs --git-commit")
	case keepDailyGiven && !gitCommit:
		return usage("--keep-daily needs --git-commit")
	case keepDailyGiven && keepDaily < 1:
		// Zero would delete every generation, including today's.
		return usage("--keep-daily must be 1 or more, not %d", keepDaily)
	case keepWeeklyGiven && !gitCommit:
		return usage("--keep-weekly needs --git-commit")
	case keepWeeklyGiven && keepWeekly < 1:
		return usage("--keep-weekly must be 1 or more, not %d", keepWeekly)
	case summaryFormatGiven && !summaryOn:
		// Silently ignoring it would look like a summary that never came.
		return usage("--summary-format needs --summary")
	case summaryFormatGiven && summaryFormat != summaryTable && summaryFormat != summaryJSON:
		return usage("--summary-format must be %s or %s, not %q", summaryTable, summaryJSON, summaryFormat)
	case len(pgSchemas) > 0 && target != targetPostgres && target != targetCockroachDB:
		return usage("--pg-schema applies to --target %s or %s only", targetPostgres, targetCockroachDB)
	case noTransaction && target != targetMySQL:
		return usage("--no-transaction applies to --target %s only", targetMySQL)
	case rowsPerInsert == 0 || rowsPerInsert > math.MaxUint32:
		return usage("--rows-per-insert must be between 1 and %d", uint64(math.MaxUint32))
	case rowsPerFile > math.MaxUint32:
		return usage("--rows-per-file must be between 0 and %d", uint64(math.MaxUint32))
	case target == targetD1 && rowsPerFile != 0:
		return usage("--rows-per-file cannot be used with --target %s", targetD1)
	case maxInsertBytes <= 0:
		return usage("--max-insert-bytes must be positive")
	case port <= 0 || port > 65535:
		return usage("--port must be between 1 and 65535")
	case jobs < 1 || jobs > source.MaxJobs:
		return usage(jobsRangeUsage, source.MaxJobs)
	case lockTimeout < 0:
		return usage("--lock-timeout must not be negative")
	case connectTimeout < 0:
		return usage("--connect-timeout must not be negative")
	case readTimeout < 0:
		return usage("--read-timeout must not be negative")
	case progressInterval < 0:
		return usage("--progress-interval must not be negative")
	case !slices.Contains([]string{progressAuto, progressBar, progressLog, progressNone}, progressMode):
		return usage("--progress must be %s, %s, %s or %s, not %q",
			progressAuto, progressBar, progressLog, progressNone, progressMode)
	case jobs > 1 && noLock:
		// Without the lock the snapshots of the connections cannot be aligned.
		return usage(jobsNoLockUsage)
	}
	// A directory is never replaced by an archive, nor a file by a directory.
	if err := dump.CheckOutput(output, archive == archiveTar); err != nil {
		return usage("-o/--output: %v", err)
	}
	ssl := source.Config{Socket: socket, SSLMode: sslMode, SSLCA: sslCA,
		TLSMinVersion: tlsMinVersion, TLSLegacyCiphers: tlsLegacyCiphers}
	if err := ssl.ValidateSSL(); err != nil {
		return usage("%v", err)
	}

	// The bar and the log share standard error: the logger writes through the bar,
	// which takes the bar off the screen for each record (B-203).
	var bar *dump.ProgressBar
	logOut := stderr
	isTTY, _ := terminalOf(stderr)
	if progressMode == progressBar || (progressMode == progressAuto && isTTY) {
		bar = dump.NewProgressBar(stderr, func() int {
			_, cols := terminalOf(stderr)
			return columnsOf(cols, getenv)
		})
		logOut = bar
		// The bar shows what the records would, so there are none even when
		// --progress-interval is given; --progress log asks for them (R-212).
		progressInterval = 0
	} else if progressMode == progressNone {
		progressInterval = 0
	}
	logger, err := newLogger(logOut, logLevel, logFormat)
	if err != nil {
		return usage("%v", err)
	}
	if defaults.warn != "" {
		logger.Warn(defaults.warn)
	}
	fm, err := parseMode(fileMode, 0o400)
	if err != nil {
		return usage("--file-mode: %v", err)
	}
	dm, err := parseMode(dirMode, 0o700)
	if err != nil {
		return usage("--dir-mode: %v", err)
	}

	for _, spec := range excludeTables {
		if _, _, err := source.SplitTableSpec(spec); err != nil {
			return usage("--exclude-table: %v", err)
		}
	}
	for _, spec := range noDataTables {
		if _, _, err := source.SplitTableSpec(spec); err != nil {
			return usage("--no-data-table: %v", err)
		}
		if slices.Contains(excludeTables, spec) {
			return usage("--no-data-table: %q is also given to --exclude-table; give it to one of them", spec)
		}
	}

	for _, spec := range whereSpecs {
		// The error does not repeat the spec: the condition is the user's text.
		db, table, _, err := source.ParseWhereSpec(spec)
		if err != nil {
			return usage("--where: %v", err)
		}
		if slices.Contains(excludeTables, db+"."+table) || slices.Contains(noDataTables, db+"."+table) {
			return usage("--where: table %q is also given to --exclude-table or --no-data-table, which have no rows to filter", db+"."+table)
		}
	}

	if _, err := latin1.ParseUTF8Specs(latin1AsUTF8); err != nil {
		return usage("--latin1-as-utf8: %v", err)
	}
	if _, err := latin1.ParseSpecs(latin1As); err != nil {
		return usage("--latin1-as: %v", err)
	}

	schemaNames, err := writer.ParsePGSchemas(pgSchemas, dbs)
	if err != nil {
		return usage("--pg-schema: %v", err)
	}

	// Unset (empty) leaves 0, which dump reads as its default. An explicit empty
	// value counts as unset, as with --file-mode and --dir-mode (review ledger R-165).
	var sortBytes int64
	if sortMemory != "" {
		n, err := parseSize(sortMemory)
		switch {
		case err != nil:
			return usage("--sort-memory: %v", err)
		case n < minSortMemory:
			return usage("--sort-memory must be at least 1MiB")
		}
		sortBytes = n
	}

	data := datafile.Options{RowsPerInsert: uint32(rowsPerInsert), MaxInsertBytes: maxInsertBytes, RowsPerFile: uint32(rowsPerFile)}
	opt := dump.Options{
		Log:        logger,
		FileMode:   fm,
		DirMode:    dm,
		SortMemory: sortBytes,
		DBs:        dbs,
		OutDir:     output,
		// Nil when the flag is not given, so the options stay as they were.
		ExcludeTables: excludeTables,
		NoDataTables:  noDataTables,
		Where:         whereSpecs,
		Latin1As:      latin1As,
		Latin1AsUTF8:  latin1AsUTF8,
		CaseSafeNames: caseSafeNames,
		Gzip:          compress == compressGzip,
		Archive:       archive == archiveTar,

		ProgressInterval: progressInterval,
		ProgressBar:      bar,
	}
	if gitCommit {
		remote := gitRemote
		if remote == "" {
			remote = "origin"
		}
		// An empty message stays empty here: dump.Run fills it from the databases.
		opt.Git = &gitgen.Options{Message: gitMessage, Binary: gitPath, Push: gitPush, Remote: remote, KeepDaily: keepDaily, KeepWeekly: keepWeekly, NoGCAggressive: noGitGCAggressive}
	}
	// dump builds the MySQL writer from Data; another writer takes the options
	// itself, and dump refuses both.
	switch {
	case format == formatJSONL:
		opt.Writer = writer.NewJSONL(data)
	case target == targetSQLite:
		opt.Writer = writer.NewSQLite(data).WithReplaceUnmappable(replaceUnmappable)
	case target == targetD1:
		opt.Writer = writer.NewD1(data).WithReplaceUnmappable(replaceUnmappable)
	case target == targetPostgres:
		opt.Writer = writer.NewPostgres(data).WithSchemaNames(schemaNames).WithReplaceUnmappable(replaceUnmappable)
	case target == targetCockroachDB:
		opt.Writer = writer.NewCockroachDB(data).WithSchemaNames(schemaNames).WithReplaceUnmappable(replaceUnmappable)
	default:
		opt.Data = data
		opt.NoTransaction = noTransaction
		// Only the MySQL writer can keep a DEFINER: SQLite and PostgreSQL write
		// no routines, triggers or events, and convert views without the clause,
		// so the flag does nothing there (B-111).
		opt.KeepDefiner = definer == definerKeep
		// The same for SQL SECURITY (B-112): no routines are written for these
		// targets and their views lose SQL SECURITY, so nothing is rewritten.
		opt.SQLSecurityInvoker = sqlSecurity == sqlSecurityInvoker
	}
	if err := checkMaskContext(fs, maskContext); err != nil {
		return dump.Options{}, err
	}
	opt.MaskContext = maskContext
	if maskRules != "" {
		rules, err := mask.Load(maskRules, mask.DefaultRegistry())
		if err != nil {
			return dump.Options{}, fmt.Errorf("--mask-rules: %w", err)
		}
		opt.Mask = rules
		opt.StrictColumns = strictColumns
		opt.StrictRules = strictRules
		// A salt that is given is checked whether or not a transform uses it, so
		// a wrong one is found before it is needed. MYSQLDANCE_SALT alone, without
		// rules, is ignored: it may be set for every run of a machine.
		if saltFile != "" || getenv(mask.SaltEnv) != "" {
			salt, err := mask.LoadSalt(saltFile, getenv)
			if err != nil {
				return dump.Options{}, fmt.Errorf("salt: %w", err)
			}
			if salt, err = withMaskContext(salt, maskContext); err != nil {
				return dump.Options{}, err
			}
			opt.MaskSalt = &salt
		}
	} else if format != formatJSONL && (saltFile != "" || getenv(mask.SaltEnv) != "") {
		// Without rules the salt is for the masking tags of column COMMENTs
		// (B-194), which Run finds in the database. A salt that is only in the
		// environment may be set for every run of a machine, so a bad one is not
		// an error: it is as if there was none. A --salt-file is asked for, and
		// Run refuses it when nothing uses it. JSON Lines refuses masking, and
		// no tag can use the salt there, so the environment salt is ignored.
		salt, err := mask.LoadSalt(saltFile, getenv)
		switch {
		case err == nil:
			if salt, err = withMaskContext(salt, maskContext); err != nil {
				return dump.Options{}, err
			}
			opt.MaskSalt = &salt
		case saltFile != "":
			return dump.Options{}, fmt.Errorf("salt: %w", err)
		}
	}
	opt.MaskSaltGiven = saltFile != ""
	if summaryOn {
		*sum = summaryConfig{enabled: true, format: summaryFormat}
	}
	opt.Source.Host, opt.Source.Port, opt.Source.Socket, opt.Source.User = host, port, socket, user
	opt.Source.SSLMode, opt.Source.SSLCA = sslMode, sslCA
	opt.Source.TLSMinVersion, opt.Source.TLSLegacyCiphers = tlsMinVersion, tlsLegacyCiphers
	opt.Source.NoLock = noLock
	opt.Source.Jobs = jobs
	opt.Source.LockTimeout = lockTimeout
	opt.Source.ConnectTimeout, opt.Source.ReadTimeout = connectTimeout, readTimeout
	if opt.Source.Password, err = loadPassword(passwordFile, defaults.password, getenv, logger); err != nil {
		return dump.Options{}, err
	}
	return opt, nil
}
