package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"mysqldance/internal/mask"
	"mysqldance/internal/scan"
	"mysqldance/internal/scanrun"
	"mysqldance/internal/source"
)

// subcommandScan is the name that makes the command scan the values of the
// columns for sensitive data (B-177) instead of dumping. Like scan-k, it counts
// only when it is the first argument and is exactly that, so a database of this
// name is dumped with the flags first: mysqldance -o out scan.
const subcommandScan = "scan"

// The exit codes of scan. A scan that found something still exits 0; only
// --check turns a finding that no masking rule covers into scanUnmasked (B-179).
const (
	scanOK        = 0
	scanUnmasked  = 1
	scanCannotRun = 2
)

// defaultScanSets are the built-in rule sets that a scan given no --scan-config
// uses. pii-columns (which matches on the names of columns) is left out; a config
// asks for it with [extend] useBuiltin.
var defaultScanSets = []string{"pii"}

// scanOptions is what the command line of scan holds.
type scanOptions struct {
	scanrun.Options
	format string
	// check makes a finding that no masking rule covers fail the run (B-179).
	check bool
}

// runScan runs the scan subcommand and returns the process exit code.
func runScan(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	opt, err := parseScan(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return scanOK
	}
	if err != nil {
		if !errors.Is(err, errUsage) {
			_, _ = fmt.Fprintf(stderr, "mysqldance scan: %v\n", err)
		}
		return scanCannotRun
	}
	ctx, stop := notifyContext(context.Background())
	defer stop()
	findings, err := scanrun.Execute(ctx, opt.Options)
	if err != nil {
		opt.Log.Error("scan failed", "error", err)
		if _, ok := errors.AsType[*scanrun.SuggestWriteError](err); ok {
			// The scan succeeded; keep the report, but the run did not do what was asked.
			reportScan(opt, findings, stdout)
		}
		return scanCannotRun
	}
	return reportScan(opt, findings, stdout)
}

// reportScan writes the findings, then returns the exit code: with --check, 1 when
// a finding is not covered by the masking rules.
func reportScan(opt scanOptions, findings []scanrun.Finding, stdout io.Writer) int {
	var err error
	if opt.SamplePercent > 0 && opt.SamplePercent < 100 {
		if opt.check {
			opt.Log.Warn("a sample can miss a rare value, so a clean --check does not mean every row is free of findings",
				"sample_percent", opt.SamplePercent)
		}
		// The table says it is a sample on its first line; JSON carries sample_percent on each finding.
		if opt.format != scanKFormatJSON {
			if _, err = fmt.Fprintf(stdout, "sampled: %d%%\n", opt.SamplePercent); err != nil {
				opt.Log.Error("scan failed", "error", err)
				return scanCannotRun
			}
		}
	}
	switch {
	case opt.format == scanKFormatJSON && opt.Rules != nil:
		err = scanrun.WriteJSONMasked(stdout, findings)
	case opt.format == scanKFormatJSON:
		err = scanrun.WriteJSON(stdout, findings)
	case opt.Rules != nil:
		err = scanrun.WriteTableMasked(stdout, findings)
	default:
		err = scanrun.WriteTable(stdout, findings)
	}
	if err != nil {
		opt.Log.Error("scan failed", "error", err)
		return scanCannotRun
	}
	if opt.check {
		if n := scanrun.Unmasked(findings); n > 0 {
			opt.Log.Warn("findings that no masking rule covers", "count", n)
			return scanUnmasked
		}
	}
	return scanOK
}

// parseScan parses the command line of scan without connecting.
func parseScan(args []string, getenv func(string) string, stderr io.Writer) (scanOptions, error) {
	fs := flag.NewFlagSet("mysqldance scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `usage: mysqldance scan [flags] DB [DB...]
       mysqldance scan --dump-dir DIR [flags] [DB...]

Scans the values of the columns for sensitive data with gitleaks-compatible
rules, and reports where it found some: the database, table, column and rule,
how many rows matched, and how many rows were scanned. Prints counts only,
never a value. Flags and database names may be mixed; after "--" every argument
is a database name.
Binary columns (BINARY, VARBINARY, BLOB, BIT, spatial, VECTOR) are not scanned,
and a NULL is not scanned. A finding is a hint, not a guarantee that nothing
else is sensitive.
With --dump-dir, it reads the files of a dump (see below) instead of a database,
so a masked dump can be checked before it is handed over.
Exit status: 0 scanned (also when something was found), 1 with --check and a
finding that no masking rule covers, 2 not run.
The password is read from --password-file, else from MYSQL_PWD, else from the
password of --defaults-file.

      --dump-dir DIR         read the .sql files (and .sql.gz) that mysqldance wrote
                             with --target mysql into DIR, not a database. Only
                             that output is read, not that of mysqldump. DB names
                             are optional and pick databases of the dump; none
                             means every one. Cannot be combined with the flags
                             of the connection, --exclude-table, --no-lock or
                             --sample-percent. The report is the same as for a
                             database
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
      --scan-config FILE     a gitleaks-compatible TOML rule file. Without it,
                             only the built-in "pii" rules are used. With it,
                             the file decides (add [extend] useBuiltin to use
                             the built-in sets "pii", "pii-columns" and "urls")
      --mask-rules FILE      a masking rule file: adds the column MASKED (key
                             "masked" in json), whether a dump with the rules
                             would mask each finding. keep, quasi-only rules
                             and DB.TABLE.* do not cover
      --check                with --mask-rules, exit with status 1 if a finding
                             is not masked (results are printed first)
      --sample-percent P     read only about P percent of the rows of each
                             table (1 to 100), chosen by a hash of the row, so
                             the same data gives the same report. A rare value
                             can be missed. The server still reads every row.
                             A table starts with a line "sampled: P%"; json has
                             sample_percent. Default: every row
      --suggest FILE         write a DRAFT of masking rules (the format of
                             --mask-rules) for what was found, to a new FILE;
                             an existing FILE is an error. Each transform is a
                             first guess from the rule that matched, and a
                             column with none is a comment. Check it before
                             use: it is a hint, not a guarantee. With
                             --mask-rules, a finding that is already masked is
                             left out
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
	var scanConfig, format, maskRules, suggest, dumpDir string
	var check bool
	var samplePercent int
	rf.register(fs)
	fs.StringVar(&scanConfig, "scan-config", "", "")
	fs.StringVar(&maskRules, "mask-rules", "", "")
	fs.BoolVar(&check, "check", false, "")
	fs.IntVar(&samplePercent, "sample-percent", 0, "")
	fs.StringVar(&suggest, "suggest", "", "")
	fs.StringVar(&format, "format", scanKFormatText, "")
	fs.StringVar(&dumpDir, "dump-dir", "", "")
	dbs, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return scanOptions{}, err
		}
		return scanOptions{}, errUsage
	}
	usage := usageFunc("scan", fs, stderr)
	switch {
	case flagSet(fs, "dump-dir") && dumpDir == "":
		return scanOptions{}, usage("--dump-dir needs a directory")
	case len(dbs) == 0 && dumpDir == "":
		return scanOptions{}, usage("at least one database name is required")
	case dumpDir != "" && dumpDirConflict(fs) != "":
		return scanOptions{}, usage("--dump-dir reads files, not a database: it cannot be combined with --%s", dumpDirConflict(fs))
	case check && maskRules == "":
		return scanOptions{}, usage("--check needs --mask-rules")
	case samplePercentSet(fs) && (samplePercent < 1 || samplePercent > 100):
		return scanOptions{}, usage("--sample-percent must be an integer from 1 to 100, not %d", samplePercent)
	case flagSet(fs, "suggest") && suggest == "":
		return scanOptions{}, usage("--suggest needs a file name")
	case format != scanKFormatText && format != scanKFormatJSON:
		return scanOptions{}, usage("--format must be %s or %s, not %q", scanKFormatText, scanKFormatJSON, format)
	}
	// A file that is already there is refused before anything is read; the file is
	// created without overwriting at the end, so a file that appears meanwhile is
	// refused too.
	if suggest != "" {
		if _, err := os.Lstat(suggest); err == nil {
			return scanOptions{}, fmt.Errorf("--suggest: %s already exists; it is not overwritten", suggest)
		} else if !errors.Is(err, os.ErrNotExist) {
			return scanOptions{}, fmt.Errorf("--suggest: %w", err)
		}
		if st, err := os.Stat(filepath.Dir(suggest)); err != nil {
			return scanOptions{}, fmt.Errorf("--suggest: %w", err)
		} else if !st.IsDir() {
			return scanOptions{}, fmt.Errorf("--suggest: %s is not a directory", filepath.Dir(suggest))
		}
	}
	var src source.Config
	var logger *slog.Logger
	if dumpDir != "" {
		// Nothing is connected to: only the log is set up.
		if logger, err = newLogger(stderr, rf.logLevel, rf.logFormat); err != nil {
			return scanOptions{}, usage("%v", err)
		}
	} else if src, logger, err = rf.resolve(fs, getenv, stderr, usage); err != nil {
		return scanOptions{}, err
	}
	var cfg *scan.Config
	if scanConfig == "" {
		cfg, err = scan.WithBuiltin(defaultScanSets...)
	} else {
		cfg, err = scan.Load(scanConfig)
	}
	if err != nil {
		return scanOptions{}, fmt.Errorf("--scan-config: %w", err)
	}
	var rules *mask.Rules
	if maskRules != "" {
		if rules, err = mask.Load(maskRules, mask.DefaultRegistry()); err != nil {
			return scanOptions{}, fmt.Errorf("--mask-rules: %w", err)
		}
	}
	return scanOptions{
		Options: scanrun.Options{Source: src, DBs: dbs, ExcludeTables: rf.excludeTables, Config: cfg, Rules: rules, DumpDir: dumpDir, SuggestPath: suggest, SamplePercent: samplePercent, Log: logger},
		format:  format,
		check:   check,
	}, nil
}

// dumpDirFlags are the flags that choose or tune a database to read: none of them
// means anything for the files of a dump, so they are refused with --dump-dir and
// not ignored.
var dumpDirFlags = []string{
	"h", "host", "P", "port", "u", "user", "socket", "password-file", "defaults-file",
	"ssl-mode", "ssl-ca", "tls-min-version", "tls-legacy-ciphers",
	"exclude-table", "no-lock", "sample-percent",
}

// dumpDirConflict returns the name of the first flag of dumpDirFlags that was
// given, or "".
func dumpDirConflict(fs *flag.FlagSet) string {
	for _, name := range dumpDirFlags {
		if flagSet(fs, name) {
			return name
		}
	}
	return ""
}

// samplePercentSet reports whether --sample-percent was given, so that 0 and a
// negative number are an error and not the default.
func samplePercentSet(fs *flag.FlagSet) bool { return flagSet(fs, "sample-percent") }

// flagSet reports whether the flag was given on the command line.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
