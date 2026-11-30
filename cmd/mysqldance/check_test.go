package main

import (
	"bytes"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/checkrun"
	"mysqldance/internal/finding"
)

func TestCheckIsASubcommandOnlyAsTheFirstArgument(t *testing.T) {
	// A database called check is dumped when the flags come first.
	got, err := parseArgs([]string{"-o", "out", "check"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DBs) != 1 || got.DBs[0] != "check" {
		t.Errorf("DBs = %v, want [check]", got.DBs)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"check2"}, noEnv, &out, &errOut); code != 1 {
		t.Errorf("run(check2) = %d, want the dump's 1 (it needs -o)", code)
	}
}

func TestParseCheckDefaults(t *testing.T) {
	got, err := parseCheck([]string{"-h", "db.example", "-P", "3307", "-u", "me", "--ssl-mode", "required", "shop", "blog"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.format != checkFormatTable || got.failOn != finding.Error {
		t.Errorf("format %q, fail-on %q: want table and error", got.format, got.failOn)
	}
	if strings.Join(got.DBs, ",") != "shop,blog" {
		t.Errorf("DBs = %v", got.DBs)
	}
	if got.Source.Host != "db.example" || got.Source.Port != 3307 || got.Source.User != "me" || got.Source.SSLMode != "required" {
		t.Errorf("connection = %+v", got.Source)
	}
	opt, err := parseCheck([]string{"--format", "json", "--fail-on", "warn", "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if opt.format != checkFormatJSON || opt.failOn != finding.Warn {
		t.Errorf("format %q, fail-on %q", opt.format, opt.failOn)
	}
}

func TestParseCheckRefusals(t *testing.T) {
	for _, args := range [][]string{
		{},                                   // no database
		{"--format", "xml", "shop"},          // unknown format
		{"--fail-on", "info", "shop"},        // only error and warn
		{"--ssl-ca", "ca.pem", "shop"},       // a CA needs a mode that checks it
		{"-P", "0", "shop"},                  // port out of range
		{"--no-lock", "shop"},                // belongs to the checks that come later
		{"--exclude-table", "a.b", "shop"},   // the same
		{"--jobs", "2", "shop"},              // the same
		{"--target", "postgres", "shop"},     // the same
		{"--no-scan", "shop"},                // the same
		{"--log-level", "loud", "shop"},      // unknown level
		{"--password-file", "/no/file", "x"}, // unreadable
	} {
		if _, err := parseCheck(args, noEnv, io.Discard); err == nil {
			t.Errorf("parseCheck(%v) must fail", args)
		}
	}
}

func TestReportCheck(t *testing.T) {
	fs := []finding.Finding{
		{ID: "C14", Severity: finding.Error, Scope: finding.Database, Object: "nope", Message: "database \"nope\" not found"},
		{ID: "C02", Severity: finding.Warn, Scope: finding.Server, Message: "plaintext", Recommend: []string{"--ssl-mode required"}},
		{ID: "C01", Severity: finding.OK, Scope: finding.Server, Message: "fine"},
	}
	checkrun.Sort(fs) // checkrun.Run sorts; reportCheck writes the order it is given
	opt := checkOptions{format: checkFormatTable, failOn: finding.Error}
	opt.Log = slog.New(slog.DiscardHandler)
	var out bytes.Buffer
	if code := reportCheck(opt, fs, &out); code != checkFound {
		t.Errorf("exit %d, want %d", code, checkFound)
	}
	if !strings.HasPrefix(out.String(), "C01") || !strings.Contains(out.String(), "Recommended options:") {
		t.Errorf("table:\n%s", out.String())
	}

	opt.format = checkFormatJSON
	out.Reset()
	reportCheck(opt, fs, &out)
	if n := strings.Count(out.String(), "\n"); n != 3 || !strings.HasPrefix(out.String(), `{"id":"C01"`) {
		t.Errorf("json lines:\n%s", out.String())
	}

	// Only a warning: 0 by default, 1 with --fail-on warn.
	warn := fs[1:2]
	if code := reportCheck(opt, warn, io.Discard); code != checkOK {
		t.Errorf("a warning exits %d with --fail-on error", code)
	}
	opt.failOn = finding.Warn
	if code := reportCheck(opt, warn, io.Discard); code != checkFound {
		t.Errorf("a warning exits %d with --fail-on warn", code)
	}
}

func TestRunCheckExitCodes(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want int
	}{
		{"help", []string{"--help"}, 0},
		{"usage error", []string{}, 2},
		{"bad format", []string{"--format", "xml", "shop"}, 2},
		{"unknown flag", []string{"--jobs", "2", "shop"}, 2},
		{"cannot connect", []string{"--socket", filepath.Join(t.TempDir(), "no.sock"), "shop"}, 2},
	} {
		var out, errOut bytes.Buffer
		if got := runCheck(tt.args, noEnv, &out, &errOut); got != tt.want {
			t.Errorf("%s: exit %d, want %d\nstderr: %s", tt.name, got, tt.want, errOut.String())
		}
		if tt.want != 0 && out.Len() != 0 {
			t.Errorf("%s: a run that did not check wrote to standard output: %q", tt.name, out.String())
		}
	}
}
