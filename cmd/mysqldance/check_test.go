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

func TestParseCheckTargetAndNoScan(t *testing.T) {
	got, err := parseCheck([]string{"shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Target != targetMySQL || got.NoScan {
		t.Errorf("defaults: target %q, no-scan %v; want mysql and false", got.Target, got.NoScan)
	}
	for _, target := range []string{targetMySQL, targetSQLite, targetPostgres, targetCockroachDB} {
		got, err := parseCheck([]string{"--target", target, "--no-scan", "shop"}, noEnv, io.Discard)
		if err != nil {
			t.Fatalf("--target %s: %v", target, err)
		}
		if got.Target != target || !got.NoScan {
			t.Errorf("--target %s --no-scan: got target %q, no-scan %v", target, got.Target, got.NoScan)
		}
	}
	// The flags may come after the database, like the others.
	if got, err := parseCheck([]string{"shop", "--target=postgres"}, noEnv, io.Discard); err != nil || got.Target != targetPostgres {
		t.Errorf("--target after the database: %+v, %v", got.Target, err)
	}
}

func TestParseCheckCaseSafeNames(t *testing.T) {
	got, err := parseCheck([]string{"shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.CaseSafeNames {
		t.Error("CaseSafeNames is on by default")
	}
	// Before and after the database.
	for _, args := range [][]string{{"--case-safe-names", "shop"}, {"shop", "--case-safe-names"}} {
		got, err := parseCheck(args, noEnv, io.Discard)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !got.CaseSafeNames {
			t.Errorf("%v: CaseSafeNames is off", args)
		}
	}
	var help bytes.Buffer
	_, _ = parseCheck([]string{"--help"}, noEnv, &help)
	if !strings.Contains(help.String(), "\n      --case-safe-names ") {
		t.Errorf("the help does not list the flag:\n%s", help.String())
	}
}

func TestCheckHelpListsTheChecks(t *testing.T) {
	var help bytes.Buffer
	_, _ = parseCheck([]string{"--help"}, noEnv, &help)
	_, list, found := strings.Cut(help.String(), "Checks:")
	list, _, ended := strings.Cut(list, "Exit status:")
	if !found || !ended {
		t.Fatalf("no list of checks in the help:\n%s", help.String())
	}
	for _, id := range []string{"C01", "C02", "C03", "C04", "C05", "C06", "C07", "C09", "C10", "C11", "C12", "C13", "C14", "C16", "C17"} {
		if !strings.Contains(list, id) {
			t.Errorf("the help does not list %s", id)
		}
	}
}

// TestParseCheckBadTargetIsTheUsageErrorOfTheDump checks that a wrong --target
// gets the dump's message and the usage, with the exit status 2.
func TestParseCheckBadTargetIsTheUsageErrorOfTheDump(t *testing.T) {
	var checkErr bytes.Buffer
	if _, err := parseCheck([]string{"--target", "oracle", "shop"}, noEnv, &checkErr); err == nil {
		t.Fatal("a wrong --target must fail")
	}
	if _, err := parseArgs([]string{"--target", "oracle", "-o", "out", "shop"}, noEnv); err == nil {
		t.Fatal("the dump must fail too")
	}
	want := `--target must be mysql, sqlite, postgres, cockroachdb or d1, not "oracle"`
	if !strings.Contains(checkErr.String(), "mysqldance check: "+want) || !strings.Contains(checkErr.String(), "usage: mysqldance check") {
		t.Errorf("check wrote:\n%s", checkErr.String())
	}
	if got := runCheck([]string{"--target", "oracle", "shop"}, noEnv, io.Discard, io.Discard); got != checkCannotRun {
		t.Errorf("exit %d, want %d", got, checkCannotRun)
	}
}

func TestParseCheckRefusals(t *testing.T) {
	for _, args := range [][]string{
		{},                                   // no database
		{"--format", "xml", "shop"},          // unknown format
		{"--fail-on", "info", "shop"},        // only error and warn
		{"--ssl-ca", "ca.pem", "shop"},       // a CA needs a mode that checks it
		{"-P", "0", "shop"},                  // port out of range
		{"--exclude-table", "a.b", "shop"},   // belongs to the checks that come later
		{"--jobs", "0", "shop"},              // below the range of the dump
		{"--jobs", "65", "shop"},             // above it
		{"--jobs", "2", "--no-lock", "shop"}, // cannot be combined
		{"--target", "oracle", "shop"},       // unknown target
		{"--target", "", "shop"},             // empty target
		{"--log-level", "loud", "shop"},      // unknown level
		{"--password-file", "/no/file", "x"}, // unreadable
	} {
		if _, err := parseCheck(args, noEnv, io.Discard); err == nil {
			t.Errorf("parseCheck(%v) must fail", args)
		}
	}
}

func TestParseCheckJobsAndNoLock(t *testing.T) {
	got, err := parseCheck([]string{"shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source.Jobs != 1 || got.Source.NoLock {
		t.Errorf("defaults: jobs %d, no-lock %v", got.Source.Jobs, got.Source.NoLock)
	}
	for _, args := range [][]string{{"--jobs", "4", "shop"}, {"-j", "4", "shop"}, {"shop", "--jobs=4"}} {
		got, err := parseCheck(args, noEnv, io.Discard)
		if err != nil || got.Source.Jobs != 4 {
			t.Errorf("parseCheck(%v): jobs %d, %v", args, got.Source.Jobs, err)
		}
	}
	got, err = parseCheck([]string{"--no-lock", "--jobs", "1", "shop"}, noEnv, io.Discard)
	if err != nil || !got.Source.NoLock || got.Source.Jobs != 1 {
		t.Errorf("--no-lock --jobs 1: %+v, %v", got.Source, err)
	}
}

// The usage errors of --jobs and --no-lock are those of the dump, with exit 2.
func TestCheckJobsUsageErrorsAreThoseOfTheDump(t *testing.T) {
	for _, args := range [][]string{
		{"--jobs", "0"},
		{"--jobs", "65"},
		{"--jobs", "2", "--no-lock"},
	} {
		var checkOut, checkErr, dumpErr bytes.Buffer
		if got := runCheck(append(args, "shop"), noEnv, &checkOut, &checkErr); got != checkCannotRun {
			t.Errorf("%v: exit %d, want %d", args, got, checkCannotRun)
		}
		run(append(args, "-o", t.TempDir(), "shop"), noEnv, io.Discard, &dumpErr)
		first, _, _ := strings.Cut(dumpErr.String(), "\n")
		_, msg, _ := strings.Cut(first, ": ")
		if !strings.HasPrefix(msg, "--jobs") || !strings.Contains(checkErr.String(), "mysqldance check: "+msg+"\n") {
			t.Errorf("%v: check wrote %q, the dump %q", args, checkErr.String(), first)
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
		{"unknown flag", []string{"--exclude-table", "a.b", "shop"}, 2},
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
