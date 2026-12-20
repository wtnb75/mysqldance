package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"mysqldance/internal/kanon"
	"mysqldance/internal/mask"
	"mysqldance/internal/source"
)

// subcommandScanK is the name that makes the command measure k-anonymity
// (B-196) instead of dumping. It counts only when it is the first argument and
// is exactly that, so a database of this name is dumped with the flags first:
// mysqldance -o out scan-k.
const subcommandScanK = "scan-k"

// The exit codes of scan-k. They differ from the dump's 0 and 1: a failed run
// and a measurement that found rows under the threshold must be told apart.
const (
	scanKOK         = 0
	scanKBelow      = 1
	scanKCannotRun  = 2
	scanKFormatText = "table"
	scanKFormatJSON = "json"
)

// scanKOptions is what the command line of scan-k holds.
type scanKOptions struct {
	kanon.Options
	format string
	// dumpDir, when set, makes the command read the files of a dump (B-197).
	dumpDir string
}

// loadPassword returns the password: the first line of the file when given, else
// MYSQL_PWD, else the password of the option file (--defaults-file). A trailing
// newline is not part of the file's password.
func loadPassword(passwordFile, defaultsPassword string, getenv func(string) string, logger *slog.Logger) (string, error) {
	pw := defaultsPassword
	if env := getenv("MYSQL_PWD"); env != "" {
		pw = env
	}
	if passwordFile != "" {
		b, err := readPasswordFile(passwordFile, logger)
		if err != nil {
			return "", fmt.Errorf("read password file: %w", err)
		}
		pw = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	}
	return pw, nil
}

// runScanK runs the scan-k subcommand and returns the process exit code.
func runScanK(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	opt, err := parseScanK(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return scanKOK
	}
	if err != nil {
		if !errors.Is(err, errUsage) {
			_, _ = fmt.Fprintf(stderr, "mysqldance scan-k: %v\n", err)
		}
		return scanKCannotRun
	}
	ctx, stop := notifyContext(context.Background())
	defer stop()
	var reports []kanon.TableReport
	if opt.dumpDir != "" {
		reports, err = kanon.RunDump(ctx, kanon.DumpOptions{Dir: opt.dumpDir, Rules: opt.Rules, K: opt.K, Log: opt.Log})
	} else {
		reports, err = kanon.Run(ctx, opt.Options)
	}
	if err != nil {
		opt.Log.Error("scan-k failed", "error", err)
		return scanKCannotRun
	}
	switch opt.format {
	case scanKFormatJSON:
		err = kanon.WriteJSON(stdout, reports)
	default:
		err = kanon.WriteTable(stdout, reports, opt.K > 0)
	}
	if err != nil {
		opt.Log.Error("scan-k failed", "error", err)
		return scanKCannotRun
	}
	if opt.K > 0 && kanon.AnyBelow(reports) {
		opt.Log.Warn("rows with k under the threshold", "k", opt.K)
		return scanKBelow
	}
	return scanKOK
}

// parseScanK parses the command line of scan-k without connecting.
func parseScanK(args []string, getenv func(string) string, stderr io.Writer) (scanKOptions, error) {
	fs := flag.NewFlagSet("mysqldance scan-k", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `usage: mysqldance scan-k [flags] --mask-rules FILE DB [DB...]
       mysqldance scan-k --dump-dir DIR [flags] --mask-rules FILE

Measures k-anonymity: for each table that has a column marked "quasi: true" in
the rule file, how many rows share each combination of values of those columns.
Prints counts only, never a value. Flags and database names may be mixed; after
"--" every argument is a database name.
With --dump-dir, it reads the files of a dump instead of a database, so a masked
dump can be measured before it is handed over.
Exit status: 0 measured (and no row under --k), 1 rows under --k, 2 not run.
The password is read from --password-file, else from MYSQL_PWD, else from the
password of --defaults-file.

      --dump-dir DIR         read the .sql files (and .sql.gz) that mysqldance wrote
                             with --target mysql into DIR, not a database. Only
                             that output is read, not that of mysqldump. No DB
                             names: every database of the dump is measured.
                             Cannot be combined with the flags of the connection,
                             --exclude-table or --no-lock. The memory used grows
                             with the number of distinct combinations of values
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
      --mask-rules FILE      the rule file (required); the columns with
                             "quasi: true" make up the quasi-identifier of
                             their table
      --k N                  exit with status 1 if a row is in a group of fewer
                             than N rows (N is at least 1; default: only report)
      --format FORMAT        table or json (one JSON object per line); default
                             table
      --exclude-table DB.TABLE
                             leave a table out, as in a dump. Repeatable
      --no-lock              do not take FLUSH TABLES WITH READ LOCK when a
                             table is not InnoDB (warn instead)
      --log-level LEVEL      debug, info, warn or error (default info). Logs go
                             to standard error
      --log-format FORMAT    text or json (default text)
`)
	}
	var rf readFlags
	var maskRules, format, dumpDir string
	var k int64
	rf.register(fs)
	fs.StringVar(&maskRules, "mask-rules", "", "")
	fs.Int64Var(&k, "k", 0, "")
	fs.StringVar(&format, "format", scanKFormatText, "")
	fs.StringVar(&dumpDir, "dump-dir", "", "")
	dbs, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return scanKOptions{}, err
		}
		return scanKOptions{}, errUsage
	}
	kGiven := false
	fs.Visit(func(f *flag.Flag) { kGiven = kGiven || f.Name == "k" })
	usage := usageFunc("scan-k", fs, stderr)
	switch {
	case maskRules == "":
		return scanKOptions{}, usage("--mask-rules is required: the columns to measure are the ones marked quasi in it")
	case flagSet(fs, "dump-dir") && dumpDir == "":
		return scanKOptions{}, usage("--dump-dir needs a directory")
	case dumpDir != "" && dumpDirConflict(fs) != "":
		return scanKOptions{}, usage("--dump-dir reads files, not a database: it cannot be combined with --%s", dumpDirConflict(fs))
	case dumpDir != "" && len(dbs) > 0:
		return scanKOptions{}, usage("--dump-dir reads files, not a database: it cannot be combined with a database name")
	case dumpDir == "" && len(dbs) == 0:
		return scanKOptions{}, usage("at least one database name is required")
	case kGiven && k < 1:
		return scanKOptions{}, usage("--k must be at least 1")
	case format != scanKFormatText && format != scanKFormatJSON:
		return scanKOptions{}, usage("--format must be %s or %s, not %q", scanKFormatText, scanKFormatJSON, format)
	}
	var src source.Config
	var logger *slog.Logger
	if dumpDir != "" {
		// Nothing is connected to: only the log is set up.
		if logger, err = newLogger(stderr, rf.logLevel, rf.logFormat); err != nil {
			return scanKOptions{}, usage("%v", err)
		}
	} else if src, logger, err = rf.resolve(fs, getenv, stderr, usage); err != nil {
		return scanKOptions{}, err
	}
	rules, err := mask.Load(maskRules, mask.DefaultRegistry())
	if err != nil {
		return scanKOptions{}, fmt.Errorf("--mask-rules: %w", err)
	}
	opt := scanKOptions{format: format, dumpDir: dumpDir}
	opt.Source, opt.DBs, opt.ExcludeTables, opt.Rules, opt.K, opt.Log = src, dbs, rf.excludeTables, rules, k, logger
	return opt, nil
}
