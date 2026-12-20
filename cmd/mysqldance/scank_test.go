package main

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

const quasiRules = "version: 1\nrules:\n  shop.users.zip:\n    quasi: true\n"

func TestScanKIsASubcommandOnlyAsTheFirstArgument(t *testing.T) {
	// A database called scan-k is dumped when the flags come first.
	got, err := parseArgs([]string{"-o", "out", "scan-k"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DBs) != 1 || got.DBs[0] != "scan-k" {
		t.Errorf("DBs = %v, want [scan-k]", got.DBs)
	}
	// A longer name is not the subcommand.
	var out, errOut bytes.Buffer
	if code := run([]string{"scan-k2"}, noEnv, &out, &errOut); code != 1 {
		t.Errorf("run(scan-k2) = %d, want the dump's 1 (it needs -o)", code)
	}
}

func TestParseScanK(t *testing.T) {
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	got, err := parseScanK([]string{"--mask-rules", rules, "--k", "5", "--format", "json", "--exclude-table", "shop.log", "shop", "blog"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.K != 5 || got.format != "json" || strings.Join(got.DBs, ",") != "shop,blog" ||
		strings.Join(got.ExcludeTables, ",") != "shop.log" || got.Rules == nil {
		t.Errorf("options = %+v", got)
	}
	got, err = parseScanK([]string{"--mask-rules", rules, "shop"}, noEnv, io.Discard)
	if err != nil || got.K != 0 || got.format != "table" {
		t.Errorf("defaults: %+v, %v", got, err)
	}
}

func TestParseScanKRefusals(t *testing.T) {
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	bad := writeFile(t, "bad.yaml", "version: 1\nrules:\n  shop.users.zip:\n    quasi: true\n    paths:\n      $.a:\n        use: nullify\n", 0o600)
	for name, args := range map[string][]string{
		"no rules":       {"shop"},
		"no database":    {"--mask-rules", rules},
		"k is zero":      {"--mask-rules", rules, "--k", "0", "shop"},
		"k is negative":  {"--mask-rules", rules, "--k", "-3", "shop"},
		"bad format":     {"--mask-rules", rules, "--format", "csv", "shop"},
		"output flag":    {"--mask-rules", rules, "-o", "out", "shop"},
		"bad rules":      {"--mask-rules", bad, "shop"},
		"missing rules":  {"--mask-rules", filepath.Join(t.TempDir(), "none.yaml"), "shop"},
		"bad exclude":    {"--mask-rules", rules, "--exclude-table", "nodot", "shop"},
		"bad ssl":        {"--mask-rules", rules, "--ssl-mode", "maybe", "shop"},
		"bad log level":  {"--mask-rules", rules, "--log-level", "loud", "shop"},
		"bad port range": {"--mask-rules", rules, "-P", "0", "shop"},
	} {
		if _, err := parseScanK(args, noEnv, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRunScanKExitCodes(t *testing.T) {
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	bad := writeFile(t, "bad.yaml", "version: 1\nrules:\n  shop.users.zip:\n    use: nope\n", 0o600)
	for _, tt := range []struct {
		name string
		args []string
		want int
	}{
		{"help", []string{"--help"}, 0},
		{"usage error", []string{"shop"}, 2},
		{"bad rule file", []string{"--mask-rules", bad, "shop"}, 2},
		{"cannot connect", []string{"--mask-rules", rules, "--socket", filepath.Join(t.TempDir(), "no.sock"), "shop"}, 2},
	} {
		var out, errOut bytes.Buffer
		if got := runScanK(tt.args, noEnv, &out, &errOut); got != tt.want {
			t.Errorf("%s: exit %d, want %d\nstderr: %s", tt.name, got, tt.want, errOut.String())
		}
		if tt.want != 0 && out.Len() != 0 {
			t.Errorf("%s: a failed run wrote to standard output: %q", tt.name, out.String())
		}
	}
}

// B-197: scan-k --dump-dir measures the files of a dump (writeScanDump, a table
// users with an id, a mail and a memo; the rows have different values).
func TestScanKDumpDir(t *testing.T) {
	dir := writeScanDump(t)
	rules := writeFile(t, "rules.yaml", "version: 1\nrules:\n  shop.users.mail:\n    quasi: true\n", 0o600)
	var out, errOut bytes.Buffer
	if code := runScanK([]string{"--dump-dir", dir, "--mask-rules", rules, "--format", "json", "--k", "2"}, noEnv, &out, &errOut); code != scanKBelow {
		t.Fatalf("exit %d, want %d\nstderr: %s", code, scanKBelow, errOut.String())
	}
	want := `{"database":"shop","table":"users","columns":["mail"],"rows":2,"groups":2,"min_k":1,` +
		`"distribution":{"1":2,"2":0,"3":0,"4":0,"5":0,"6-9":0,"10-99":0,"100+":0},"below":2}` + "\n"
	if out.String() != want {
		t.Errorf("stdout = %s\nwant     %s", out.String(), want)
	}
	for _, v := range []string{"a@example.com", "call"} {
		if strings.Contains(out.String()+errOut.String(), v) {
			t.Errorf("the output holds the value %q", v)
		}
	}
	var again, table bytes.Buffer
	if code := runScanK([]string{"--dump-dir", dir, "--mask-rules", rules, "--format", "json", "--k", "2"}, noEnv, &again, io.Discard); code != scanKBelow || again.String() != out.String() {
		t.Errorf("the report is not deterministic")
	}
	if code := runScanK([]string{"--dump-dir", dir, "--mask-rules", rules}, noEnv, &table, io.Discard); code != scanKOK || !strings.HasPrefix(table.String(), "DATABASE") || strings.Contains(table.String(), "a@example.com") {
		t.Errorf("table: exit %d\n%s", code, table.String())
	}
	if code := runScanK([]string{"--dump-dir", dir, "--mask-rules", rules, "--k", "1"}, noEnv, io.Discard, io.Discard); code != scanKOK {
		t.Errorf("--k 1: exit %d, want 0", code)
	}
}

func TestScanKDumpDirRefusals(t *testing.T) {
	dir := writeScanDump(t)
	rules := writeFile(t, "rules.yaml", "version: 1\nrules:\n  shop.users.mail:\n    quasi: true\n", 0o600)
	for _, extra := range [][]string{
		{"shop"}, {"-h", "db.example"}, {"-u", "root"}, {"--socket", "/x"}, {"--password-file", "/x"},
		{"--defaults-file", "/x"}, {"--ssl-mode", "disabled"}, {"--exclude-table", "shop.log"}, {"--no-lock"},
	} {
		args := append([]string{"--dump-dir", dir, "--mask-rules", rules}, extra...)
		var errOut bytes.Buffer
		if code := runScanK(args, noEnv, io.Discard, &errOut); code != scanKCannotRun {
			t.Errorf("%v: exit %d, want 2", extra, code)
		} else if !strings.Contains(errOut.String(), "--dump-dir") {
			t.Errorf("%v: the message does not name --dump-dir: %s", extra, errOut.String())
		}
	}
	for name, args := range map[string][]string{
		"empty dir":     {"--dump-dir", "", "--mask-rules", rules},
		"no rules":      {"--dump-dir", dir},
		"missing dir":   {"--dump-dir", filepath.Join(t.TempDir(), "none"), "--mask-rules", rules},
		"no dump":       {"--dump-dir", t.TempDir(), "--mask-rules", rules},
		"no such table": {"--dump-dir", dir, "--mask-rules", writeFile(t, "r2.yaml", "version: 1\nrules:\n  shop.nope.x:\n    quasi: true\n", 0o600)},
	} {
		var out bytes.Buffer
		if code := runScanK(args, noEnv, &out, io.Discard); code != scanKCannotRun || out.Len() != 0 {
			t.Errorf("%s: exit %d, stdout %q; want 2 and nothing", name, code, out.String())
		}
	}
}
