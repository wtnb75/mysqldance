package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"mysqldance/internal/mask"
	"mysqldance/internal/maskvalue"
)

// subcommandMaskValue is the name that makes the command mask the values it reads
// from standard input with the rule of one column (B-200) instead of dumping. Like
// the other subcommands it counts only when it is the first argument and is
// exactly that, so a database of this name is dumped with the flags first:
// mysqldance -o out mask-value.
const subcommandMaskValue = "mask-value"

// The exit codes of mask-value.
const (
	maskValueOK        = 0
	maskValueCannotRun = 2
)

// maskValueExecute reads the catalog of the server; a test replaces it.
var maskValueExecute = maskvalue.Execute

// maskValueStdin is where the values come from; a test replaces it.
var maskValueStdin io.Reader = os.Stdin

// maskValueOptions is what the command line of mask-value holds.
type maskValueOptions = maskvalue.Options

// runMaskValue runs the mask-value subcommand and returns the process exit code.
// The values it reads and writes are the ones the rules hide, and the person who
// gives them is the one who sees the result, so it does not refuse a redirect or a
// pipe as mask-preview does.
func runMaskValue(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	opt, err := parseMaskValue(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return maskValueOK
	}
	if err != nil {
		if !errors.Is(err, errUsage) {
			_, _ = fmt.Fprintf(stderr, "mysqldance mask-value: %v\n", err)
		}
		return maskValueCannotRun
	}
	ctx, stop := notifyContext(context.Background())
	defer stop()
	opt.In, opt.Out = maskValueStdin, stdout
	if err := maskValueExecute(ctx, opt); err != nil {
		// The error names a line number, never a value.
		opt.Log.Error("mask-value failed", "error", err)
		return maskValueCannotRun
	}
	return maskValueOK
}

// parseMaskValue parses the command line of mask-value without connecting.
func parseMaskValue(args []string, getenv func(string) string, stderr io.Writer) (maskValueOptions, error) {
	fs := flag.NewFlagSet("mysqldance mask-value", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `usage: mysqldance mask-value [flags] --mask-rules FILE --column DB.TABLE.COLUMN

Reads values from standard input, one per line, and writes for each the value
that a dump with the same rules and salt writes for it in that column, one per
line. It reads no row of any table: the server is asked for the type and the
character set of the columns only. It writes no file.
WARNING: the values you give and the values it writes are the ones the rules
hide. Anyone who has the salt can use it to map a masked value back to the
original it came from, so use it only where the person at the screen may see
both. They appear on your screen and can stay in the history of your shell and
in the log of whatever records your terminal. Where the output goes is for you
to decide: it is not refused when it is not a terminal.
A line is a value as it is (an empty line is the empty string); a NULL result is
written as NULL, and a newline, a carriage return and a backslash of a result are
written as \n, \r and \\. A value that does not fit the type or the character
set of the column, a column without a rule that changes values, and a column
that does not exist stop the command with an error that names the line number
only, never a value. The password is read from --password-file, else from
MYSQL_PWD, else from the password of --defaults-file.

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
      --column DB.TABLE.COLUMN  the column whose rule is applied (required)
      --salt-file FILE       file holding the salt, as for a dump; else
                             MYSQLDANCE_SALT
      --mask-context NAME    derive the salt from the salt and NAME, as for a dump
      --log-level LEVEL      debug, info, warn or error (default info). Logs go
                             to standard error
      --log-format FORMAT    text or json (default text)
`)
	}
	var rf readFlags
	var maskRules, saltFile, maskContext, column string
	rf.registerConn(fs)
	fs.StringVar(&maskRules, "mask-rules", "", "")
	fs.StringVar(&column, "column", "", "")
	fs.StringVar(&saltFile, "salt-file", "", "")
	fs.StringVar(&maskContext, "mask-context", "", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return maskValueOptions{}, err
		}
		return maskValueOptions{}, errUsage
	}
	usage := usageFunc("mask-value", fs, stderr)
	switch {
	case maskRules == "":
		return maskValueOptions{}, usage("--mask-rules is required")
	case column == "":
		return maskValueOptions{}, usage("--column DB.TABLE.COLUMN is required")
	case len(rest) > 0:
		return maskValueOptions{}, usage("unexpected argument %q: name the column with --column DB.TABLE.COLUMN", rest[0])
	}
	if _, err := mask.SplitKey(column); err != nil {
		return maskValueOptions{}, usage("--column: %v", err)
	}
	src, logger, err := rf.resolve(fs, getenv, stderr, usage)
	if err != nil {
		return maskValueOptions{}, err
	}
	if err := checkMaskContext(fs, maskContext); err != nil {
		return maskValueOptions{}, err
	}
	rules, err := mask.Load(maskRules, mask.DefaultRegistry())
	if err != nil {
		return maskValueOptions{}, fmt.Errorf("--mask-rules: %w", err)
	}
	opt := maskValueOptions{Source: src, Column: column, Rules: rules, Log: logger}
	// As in a dump: a salt that is given is checked whether or not a transform uses it.
	if saltFile != "" || getenv(mask.SaltEnv) != "" {
		salt, err := mask.LoadSalt(saltFile, getenv)
		if err != nil {
			return maskValueOptions{}, fmt.Errorf("salt: %w", err)
		}
		if salt, err = withMaskContext(salt, maskContext); err != nil {
			return maskValueOptions{}, err
		}
		opt.Salt = &salt
	}
	return opt, nil
}
