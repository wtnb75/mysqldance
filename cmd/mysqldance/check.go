package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"mysqldance/internal/checkrun"
	"mysqldance/internal/finding"
	"mysqldance/internal/source"
)

// subcommandCheck is the name that makes the command check the source server
// (design document, section 13) instead of dumping. Like scan, it counts only
// when it is the first argument and is exactly that, so a database of this name
// is dumped with the flags first: mysqldance -o out check.
const subcommandCheck = "check"

// The values of --format of check.
const (
	checkFormatTable = "table"
	checkFormatJSON  = "json"
)

// The exit codes of check (design document, section 13.5). The dump keeps 0
// and 1; check tells "a problem was found" (1) from "could not check" (2).
const (
	checkOK        = 0
	checkFound     = 1
	checkCannotRun = 2
)

// checkOptions is what the command line of check holds.
type checkOptions struct {
	checkrun.Options
	format string
	failOn finding.Severity
}

// runCheck runs the check subcommand and returns the process exit code.
func runCheck(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	opt, err := parseCheck(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return checkOK
	}
	if err != nil {
		if !errors.Is(err, errUsage) {
			_, _ = fmt.Fprintf(stderr, "mysqldance check: %v\n", err)
		}
		return checkCannotRun
	}
	ctx, stop := notifyContext(context.Background())
	defer stop()
	findings, err := checkrun.Run(ctx, opt.Options)
	if err != nil {
		opt.Log.Error("check failed", "error", err)
		return checkCannotRun
	}
	return reportCheck(opt, findings, stdout)
}

// reportCheck writes the results, then returns the exit code: 1 when one is at
// --fail-on or above.
func reportCheck(opt checkOptions, findings []finding.Finding, stdout io.Writer) int {
	var err error
	if opt.format == checkFormatJSON {
		err = checkrun.WriteJSON(stdout, findings)
	} else {
		err = checkrun.WriteTable(stdout, findings)
	}
	if err != nil {
		opt.Log.Error("check failed", "error", err)
		return checkCannotRun
	}
	return checkrun.ExitCode(findings, opt.failOn)
}

// parseCheck parses the command line of check without connecting.
func parseCheck(args []string, getenv func(string) string, stderr io.Writer) (checkOptions, error) {
	fs := flag.NewFlagSet("mysqldance check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `usage: mysqldance check [flags] DB [DB...]

Asks the source server what a dump would run into, and lists every finding
instead of stopping at the first. It only reads: it sends SELECT, SHOW, SET of
session variables, START TRANSACTION READ ONLY and ROLLBACK, takes no lock and
writes no file. Standard output holds the results only; the log goes to standard
error. Flags and database names may be mixed; after "--" every argument is a
database name.
Checks: C01 server version and dialect, C02 TLS of this connection, C03 the
RELOAD privilege of the global read lock that the dump needs, C04 views whose
definition the account may not read, C05 columns it may not read and the TRIGGER
privilege, C06 tables that are not InnoDB (a warn with --no-lock), C07 objects
that cannot be dumped (a MariaDB SEQUENCE), C09 zero dates (the columns that
hold one, and the settings and defaults that make one), C10
lower_case_table_names (where it is 0, the file names of the dump that
collide ignoring case; see --case-safe-names), C11 what --target postgres,
cockroachdb, sqlite or d1 cannot hold (the values the dump would stop on, and what it would warn
it does not carry over), C12 latin1 columns with non-ASCII
bytes (whether they are UTF-8, with the keys of example rows in the output), C13
large tables without a key, C14 the databases (a system database, or one that
does not exist), C16 the character sets and collations of the columns of each
database, C17 values with bytes their character set has no character for (cp932,
sjis and others; a count per column).
Exit status: 0 no finding at --fail-on or above, 1 at least one, 2 could not
check (a wrong flag, no connection or login, a failed query). A failed TLS
handshake is a finding (C02), so it exits 1; so is, with TLS, a connection cut
with "unexpected EOF".
The password is read from --password-file, else from MYSQL_PWD, else from the
password of --defaults-file.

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
      --tls-min-version V    1.0, 1.1, 1.2 or 1.3 (default 1.2); see the README
      --tls-legacy-ciphers   also offer RSA key exchange cipher suites. Both only
                             with a mode that uses TLS
      --target DBMS          mysql, sqlite, postgres, cockroachdb or d1: the
                             --target of the dump to ask about; it sets the
                             severity of C09 and C17, what C11 reports and
                             whether C12 recommends --latin1-as-utf8 (default
                             mysql)
      --replace-unmappable   the --replace-unmappable of the dump to ask about:
                             with --target sqlite, postgres, cockroachdb or d1,
                             C17 is a warn instead of an error. No effect with
                             --target mysql
      --case-safe-names      the --case-safe-names of the dump to ask about: C10
                             compares the file names that the dump then writes
  -j, --jobs N               the --jobs of the dump to ask about, 1 to 64 (default
                             1); above 1 the dump needs RELOAD (C03)
      --no-lock              the --no-lock of the dump to ask about; it cannot be
                             combined with --jobs above 1
      --no-scan              do not read the rows of the tables (C09 counts the
                             zero dates in them, C11 the values, C12 the latin1
                             values, C17 the codes without a character); the
                             checks of the structure run, and one info says what
                             was left out
      --format FORMAT        table or json (one JSON object per line: id,
                             severity, scope, object, message, recommend);
                             default table
      --fail-on SEVERITY     error or warn: the lowest severity that exits with
                             status 1 (default error)
      --log-level LEVEL      debug, info, warn or error (default info). Logs go
                             to standard error
      --log-format FORMAT    text or json (default text)
`)
	}
	var rf readFlags
	var format, failOn, target string
	var noScan, replaceUnmappable, caseSafeNames bool
	var jobs int
	rf.registerConn(fs)
	fs.BoolVar(&rf.noLock, "no-lock", false, "")
	fs.IntVar(&jobs, "j", 1, "")
	fs.IntVar(&jobs, "jobs", 1, "")
	fs.StringVar(&target, "target", targetMySQL, "")
	fs.BoolVar(&noScan, "no-scan", false, "")
	fs.BoolVar(&replaceUnmappable, "replace-unmappable", false, "")
	fs.BoolVar(&caseSafeNames, "case-safe-names", false, "")
	fs.StringVar(&format, "format", checkFormatTable, "")
	fs.StringVar(&failOn, "fail-on", string(finding.Error), "")
	dbs, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return checkOptions{}, err
		}
		return checkOptions{}, errUsage
	}
	usage := usageFunc("check", fs, stderr)
	if len(dbs) == 0 {
		return checkOptions{}, usage("at least one database name is required")
	}
	if format != checkFormatTable && format != checkFormatJSON {
		return checkOptions{}, usage("--format must be %s or %s, not %q", checkFormatTable, checkFormatJSON, format)
	}
	if !validTarget(target) {
		return checkOptions{}, usage("%s", targetUsage(target))
	}
	if jobs < 1 || jobs > source.MaxJobs {
		return checkOptions{}, usage(jobsRangeUsage, source.MaxJobs)
	}
	if jobs > 1 && rf.noLock {
		return checkOptions{}, usage(jobsNoLockUsage)
	}
	level, err := checkrun.ParseFailOn(failOn)
	if err != nil {
		return checkOptions{}, usage("%v", err)
	}
	src, logger, err := rf.resolve(fs, getenv, stderr, usage)
	if err != nil {
		return checkOptions{}, err
	}
	src.Jobs = jobs
	return checkOptions{
		Options: checkrun.Options{
			Source: src, DBs: dbs, Log: logger,
			Target: target, NoScan: noScan, ReplaceUnmappable: replaceUnmappable,
			CaseSafeNames: caseSafeNames,
		},
		format: format,
		failOn: level,
	}, nil
}
