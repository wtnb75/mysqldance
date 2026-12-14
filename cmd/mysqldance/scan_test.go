package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/scanrun"
)

const ownRule = "[[rules]]\nid = \"own\"\nregex = 'zzz+'\n"

func TestScanIsASubcommandOnlyAsTheFirstArgument(t *testing.T) {
	// A database called scan is dumped when the flags come first.
	got, err := parseArgs([]string{"-o", "out", "scan"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DBs) != 1 || got.DBs[0] != "scan" {
		t.Errorf("DBs = %v, want [scan]", got.DBs)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"scan2"}, noEnv, &out, &errOut); code != 1 {
		t.Errorf("run(scan2) = %d, want the dump's 1 (it needs -o)", code)
	}
}

func TestParseScanDefaultsToTheBuiltinPII(t *testing.T) {
	got, err := parseScan([]string{"--exclude-table", "shop.log", "--format", "json", "shop", "blog"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.format != "json" || strings.Join(got.DBs, ",") != "shop,blog" || strings.Join(got.ExcludeTables, ",") != "shop.log" {
		t.Errorf("options = %+v", got)
	}
	if m := got.Config.Scan("shop.users.mail", "a@example.com"); len(m) != 1 || m[0].RuleID != "pii-email" {
		t.Errorf("pii-email did not match: %+v", m)
	}
	// pii-columns (by column name) is used only when a config asks for it.
	if m := got.Config.Scan("shop.users.last_name", "hunter2"); len(m) != 0 {
		t.Errorf("pii-columns is on by default: %+v", m)
	}
	if m := got.Config.Scan("shop.t.c", "https://hooks.slack.com/x"); len(m) != 0 {
		t.Errorf("urls is on by default: %+v", m)
	}
	def, err := parseScan([]string{"shop"}, noEnv, io.Discard)
	if err != nil || def.format != "table" {
		t.Errorf("default: %+v, %v", def, err)
	}
}

func TestParseScanConfigReplacesTheDefault(t *testing.T) {
	// A config without useBuiltin uses no built-in rule.
	cfg := writeFile(t, "scan.toml", ownRule, 0o600)
	got, err := parseScan([]string{"--scan-config", cfg, "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if m := got.Config.Scan("shop.t.c", "a@example.com"); len(m) != 0 {
		t.Errorf("a built-in rule is on: %+v", m)
	}
	if m := got.Config.Scan("shop.t.c", "zzzz"); len(m) != 1 || m[0].RuleID != "own" {
		t.Errorf("own rule: %+v", m)
	}
	// A config that asks for pii-columns gets it.
	cols := writeFile(t, "cols.toml", "[extend]\nuseBuiltin = [\"pii-columns\"]\n", 0o600)
	got, err = parseScan([]string{"--scan-config", cols, "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if m := got.Config.Scan("shop.users.last_name", "hunter2"); len(m) == 0 {
		t.Error("pii-columns was not used")
	}
}

func TestParseScanRefusals(t *testing.T) {
	bad := writeFile(t, "bad.toml", "[[rules]]\nid = \"r\"\nregex = '('\n", 0o600)
	for name, args := range map[string][]string{
		"no database":    {},
		"bad format":     {"--format", "csv", "shop"},
		"output flag":    {"-o", "out", "shop"},
		"bad config":     {"--scan-config", bad, "shop"},
		"missing config": {"--scan-config", filepath.Join(t.TempDir(), "none.toml"), "shop"},
		"bad exclude":    {"--exclude-table", "nodot", "shop"},
		"bad ssl":        {"--ssl-mode", "maybe", "shop"},
		"bad log level":  {"--log-level", "loud", "shop"},
		"bad port range": {"-P", "0", "shop"},
	} {
		if _, err := parseScan(args, noEnv, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseScanMaskRulesAndCheck(t *testing.T) {
	rules := writeFile(t, "rules.yml", "version: 1\nrules:\n  shop.users.email:\n    use: keep\n", 0o600)
	got, err := parseScan([]string{"--mask-rules", rules, "--check", "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rules == nil || !got.check {
		t.Errorf("options = %+v", got)
	}
	plain, err := parseScan([]string{"--mask-rules", rules, "shop"}, noEnv, io.Discard)
	if err != nil || plain.Rules == nil || plain.check {
		t.Errorf("without --check: %+v, %v", plain, err)
	}
	none, err := parseScan([]string{"shop"}, noEnv, io.Discard)
	if err != nil || none.Rules != nil {
		t.Errorf("without --mask-rules: %+v, %v", none, err)
	}
	badRules := writeFile(t, "bad.yml", "version: 2\n", 0o600)
	for name, args := range map[string][]string{
		"--check alone":     {"--check", "shop"},
		"missing rule file": {"--mask-rules", filepath.Join(t.TempDir(), "none.yml"), "shop"},
		"bad rule file":     {"--mask-rules", badRules, "shop"},
	} {
		if _, err := parseScan(args, noEnv, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReportScan(t *testing.T) {
	covered := scanrun.Finding{DB: "shop", Table: "users", Column: "mail", Rule: "pii-email", Rows: 1, Scanned: 2, Masked: true}
	open := scanrun.Finding{DB: "shop", Table: "users", Column: "memo", Rule: "pii-email", Rows: 1, Scanned: 2}
	for _, tt := range []struct {
		name     string
		opt      scanOptions
		findings []scanrun.Finding
		want     int
		contains string
		absent   string
	}{
		{"no rules: unchanged", scanOptions{}, []scanrun.Finding{open}, 0, "SCANNED\n", "MASKED"},
		{"rules, no check", scanOptions{Options: scanrun.Options{Rules: &mask.Rules{}}}, []scanrun.Finding{open}, 0, "MASKED", ""},
		{"check, unmasked", scanOptions{Options: scanrun.Options{Rules: &mask.Rules{}}, check: true}, []scanrun.Finding{covered, open}, 1, "no", ""},
		{"check, all masked", scanOptions{Options: scanrun.Options{Rules: &mask.Rules{}}, check: true}, []scanrun.Finding{covered}, 0, "yes", ""},
		{"check, nothing found", scanOptions{Options: scanrun.Options{Rules: &mask.Rules{}}, check: true}, nil, 0, "MASKED", ""},
		{"json with rules", scanOptions{Options: scanrun.Options{Rules: &mask.Rules{}}, format: "json"}, []scanrun.Finding{open}, 0, `"masked":false`, ""},
		{"json without rules", scanOptions{format: "json"}, []scanrun.Finding{open}, 0, `"scanned":2}`, "masked"},
	} {
		var out bytes.Buffer
		opt := tt.opt
		opt.Log = slog.New(slog.DiscardHandler)
		if got := reportScan(opt, tt.findings, &out); got != tt.want {
			t.Errorf("%s: exit %d, want %d", tt.name, got, tt.want)
		}
		if !strings.Contains(out.String(), tt.contains) || (tt.absent != "" && strings.Contains(out.String(), tt.absent)) {
			t.Errorf("%s: output %q", tt.name, out.String())
		}
	}
}

func TestRunScanExitCodes(t *testing.T) {
	bad := writeFile(t, "bad.toml", "[[rules]]\nid = \"r\"\nregex = '('\n", 0o600)
	for _, tt := range []struct {
		name string
		args []string
		want int
	}{
		{"help", []string{"--help"}, 0},
		{"usage error", []string{}, 2},
		{"bad config", []string{"--scan-config", bad, "shop"}, 2},
		{"--check needs rules", []string{"--check", "shop"}, 2},
		{"cannot connect", []string{"--socket", filepath.Join(t.TempDir(), "no.sock"), "shop"}, 2},
	} {
		var out, errOut bytes.Buffer
		if got := runScan(tt.args, noEnv, &out, &errOut); got != tt.want {
			t.Errorf("%s: exit %d, want %d\nstderr: %s", tt.name, got, tt.want, errOut.String())
		}
		if tt.want != 0 && out.Len() != 0 {
			t.Errorf("%s: a failed run wrote to standard output: %q", tt.name, out.String())
		}
	}
}

func TestParseScanSamplePercent(t *testing.T) {
	none, err := parseScan([]string{"shop"}, noEnv, io.Discard)
	if err != nil || none.SamplePercent != 0 {
		t.Errorf("default: %+v, %v", none, err)
	}
	for _, p := range []string{"1", "50", "100"} {
		got, err := parseScan([]string{"--sample-percent", p, "shop"}, noEnv, io.Discard)
		if err != nil || strconv.Itoa(got.SamplePercent) != p {
			t.Errorf("%s: %+v, %v", p, got, err)
		}
	}
	for _, p := range []string{"0", "-1", "101", "1.5", "ten", ""} {
		if _, err := parseScan([]string{"--sample-percent", p, "shop"}, noEnv, io.Discard); err == nil {
			t.Errorf("--sample-percent %q accepted", p)
		}
	}
}

func TestReportScanSampled(t *testing.T) {
	f := scanrun.Finding{DB: "shop", Table: "users", Column: "mail", Rule: "pii-email", Rows: 1, Scanned: 2, SamplePercent: 10}
	var tbl bytes.Buffer
	opt := scanOptions{Options: scanrun.Options{SamplePercent: 10, Log: slog.New(slog.DiscardHandler)}}
	if got := reportScan(opt, []scanrun.Finding{f}, &tbl); got != 0 || !strings.HasPrefix(tbl.String(), "sampled: 10%\nDATABASE") {
		t.Errorf("table: exit %d, %q", got, tbl.String())
	}
	var js bytes.Buffer
	opt.format = "json"
	if got := reportScan(opt, []scanrun.Finding{f}, &js); got != 0 || !strings.Contains(js.String(), `"sample_percent":10`) || strings.Contains(js.String(), "sampled:") {
		t.Errorf("json: exit %d, %q", got, js.String())
	}
}

func TestReportScanWarnsOnceWithCheckAndASample(t *testing.T) {
	for _, tt := range []struct {
		name    string
		percent int
		check   bool
		want    int
	}{{"sample and check", 10, true, 1}, {"sample only", 10, false, 0}, {"check only", 0, true, 0}} {
		var logs bytes.Buffer
		opt := scanOptions{Options: scanrun.Options{SamplePercent: tt.percent, Rules: &mask.Rules{}, Log: slog.New(slog.NewTextHandler(&logs, nil))}, check: tt.check}
		reportScan(opt, nil, io.Discard)
		if n := strings.Count(logs.String(), "can miss a rare value"); n != tt.want {
			t.Errorf("%s: %d warnings, want %d: %s", tt.name, n, tt.want, logs.String())
		}
	}
}

func TestParseScanSuggest(t *testing.T) {
	dir := t.TempDir()
	draft := filepath.Join(dir, "draft.yml")
	got, err := parseScan([]string{"--suggest", draft, "shop"}, noEnv, io.Discard)
	if err != nil || got.SuggestPath != draft {
		t.Fatalf("--suggest: %+v, %v", got, err)
	}
	// A format of its own does not change it.
	if got, err = parseScan([]string{"--suggest", draft, "--format", "json", "shop"}, noEnv, io.Discard); err != nil || got.SuggestPath != draft {
		t.Fatalf("--suggest with --format: %+v, %v", got, err)
	}
	existing := writeFile(t, "existing.yml", "keep me\n", 0o600)
	for name, args := range map[string][]string{
		"existing file": {"--suggest", existing, "shop"},
		"empty name":    {"--suggest", "", "shop"},
	} {
		if _, err := parseScan(args, noEnv, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep me\n" {
		t.Errorf("the existing file changed: %q, %v", data, err)
	}
	// A flag without a value is a usage error.
	if _, err := parseScan([]string{"--suggest"}, noEnv, io.Discard); err == nil {
		t.Error("--suggest without a value was accepted")
	}
}

func TestParseScanSuggestNeedsADirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nodir", "draft.yml")
	if _, err := parseScan([]string{"--suggest", missing, "shop"}, noEnv, io.Discard); err == nil {
		t.Fatal("a missing directory must be refused before the scan")
	}
}
