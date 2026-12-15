package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"mysqldance/internal/mask"
	"mysqldance/internal/maskpreview"
	"mysqldance/internal/source"
)

// subcommandMaskPreview is the name that makes the command show what the masking
// rules do to the first rows of a table (B-192) instead of dumping. Like scan, it
// counts only when it is the first argument and is exactly that, so a database of
// this name is dumped with the flags first: mysqldance -o out mask-preview.
const subcommandMaskPreview = "mask-preview"

// The exit codes of mask-preview.
const (
	maskPreviewOK        = 0
	maskPreviewCannotRun = 2
)

// defaultPreviewRows is the number of rows of --rows when it is not given.
const defaultPreviewRows = 5

// maskPreviewExecute reads the server; a test replaces it.
var maskPreviewExecute = maskpreview.Execute

// maskPreviewOptions is what the command line of mask-preview holds.
type maskPreviewOptions struct {
	maskpreview.Options
	// yes is --yes: the output may go to a file or a pipe.
	yes bool
}

// runMaskPreview runs the mask-preview subcommand and returns the process exit
// code. The values it shows are the ones the rules hide, so it writes them only
// to a terminal, or when --yes says that is meant.
func runMaskPreview(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	opt, err := parseMaskPreview(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return maskPreviewOK
	}
	if err != nil {
		if !errors.Is(err, errUsage) {
			_, _ = fmt.Fprintf(stderr, "mysqldance mask-preview: %v\n", err)
		}
		return maskPreviewCannotRun
	}
	// Before the server is asked, so that nothing is read for nothing.
	if tty, _ := terminalOf(stdout); !tty && !opt.yes {
		_, _ = fmt.Fprintln(stderr, "mysqldance mask-preview: standard output is not a terminal, and it would receive values before they are masked: "+
			"use --yes if it is meant (they may stay in a file, a pipe or the log of whatever reads it)")
		return maskPreviewCannotRun
	}
	ctx, stop := notifyContext(context.Background())
	defer stop()
	previews, err := maskPreviewExecute(ctx, opt.Options)
	if err != nil {
		opt.Log.Error("mask-preview failed", "error", err)
		return maskPreviewCannotRun
	}
	if err := maskpreview.Write(stdout, previews); err != nil {
		opt.Log.Error("mask-preview failed", "error", err)
		return maskPreviewCannotRun
	}
	return maskPreviewOK
}

// parseMaskPreview parses the command line of mask-preview without connecting.
func parseMaskPreview(args []string, getenv func(string) string, stderr io.Writer) (maskPreviewOptions, error) {
	fs := flag.NewFlagSet("mysqldance mask-preview", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `usage: mysqldance mask-preview [flags] --mask-rules FILE --table DB.TABLE

Reads the first rows of a table and shows, for each column that has a masking
rule, the value before and after the rule, so that you can see what a dump with
the rules would write. It writes no file.
WARNING: it shows the values as they are in the server, before the rules. They
are the ones the rules hide, so they appear on your screen, and they can stay in
the history of your shell and in the log of whatever records your terminal. It
refuses to write to anything but a terminal unless --yes is given.
A line is COLUMN, before and after, separated by a tab; a control character of a
value is written as an escape. The rows are the first ones in the order of a
dump's key. The password is read from --password-file, else from MYSQL_PWD, else
from the password of --defaults-file.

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
      --mask-rules FILE      the masking rule file (required)
      --salt-file FILE       file holding the salt, as for a dump; else
                             MYSQLDANCE_SALT
      --mask-context NAME    derive the salt from the salt and NAME, as for a dump
      --table DB.TABLE       a table to show (required). Repeatable
      --rows N               how many rows of each table (default 5)
      --yes                  write to a file or a pipe, not only to a terminal
      --log-level LEVEL      debug, info, warn or error (default info). Logs go
                             to standard error
      --log-format FORMAT    text or json (default text)
`)
	}
	var rf readFlags
	var maskRules, saltFile, maskContext string
	var tables stringList
	var rows int
	var yes bool
	rf.registerConn(fs)
	fs.StringVar(&maskRules, "mask-rules", "", "")
	fs.StringVar(&saltFile, "salt-file", "", "")
	fs.StringVar(&maskContext, "mask-context", "", "")
	fs.Var(&tables, "table", "")
	fs.IntVar(&rows, "rows", defaultPreviewRows, "")
	fs.BoolVar(&yes, "yes", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return maskPreviewOptions{}, err
		}
		return maskPreviewOptions{}, errUsage
	}
	usage := usageFunc("mask-preview", fs, stderr)
	switch {
	case maskRules == "":
		return maskPreviewOptions{}, usage("--mask-rules is required")
	case len(tables) == 0:
		return maskPreviewOptions{}, usage("--table DB.TABLE is required")
	case len(rest) > 0:
		return maskPreviewOptions{}, usage("unexpected argument %q: name the tables with --table DB.TABLE", rest[0])
	case rows < 1:
		return maskPreviewOptions{}, usage("--rows must be at least 1, not %d", rows)
	}
	for _, spec := range tables {
		if _, _, err := source.SplitTableSpec(spec); err != nil {
			return maskPreviewOptions{}, usage("--table: %v", err)
		}
	}
	src, logger, err := rf.resolve(fs, getenv, stderr, usage)
	if err != nil {
		return maskPreviewOptions{}, err
	}
	if err := checkMaskContext(fs, maskContext); err != nil {
		return maskPreviewOptions{}, err
	}
	rules, err := mask.Load(maskRules, mask.DefaultRegistry())
	if err != nil {
		return maskPreviewOptions{}, fmt.Errorf("--mask-rules: %w", err)
	}
	opt := maskPreviewOptions{yes: yes}
	opt.Source, opt.Tables, opt.Rows, opt.Rules, opt.Log = src, tables, rows, rules, logger
	// As in a dump: a salt that is given is checked whether or not a transform uses it.
	if saltFile != "" || getenv(mask.SaltEnv) != "" {
		salt, err := mask.LoadSalt(saltFile, getenv)
		if err != nil {
			return maskPreviewOptions{}, fmt.Errorf("salt: %w", err)
		}
		if salt, err = withMaskContext(salt, maskContext); err != nil {
			return maskPreviewOptions{}, err
		}
		opt.Salt = &salt
	}
	return opt, nil
}
