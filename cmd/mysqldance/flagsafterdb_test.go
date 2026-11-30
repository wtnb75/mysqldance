package main

import (
	"io"
	"reflect"
	"testing"
)

// The flags may come before, between and after the database names, in the dump
// and in every subcommand that takes them (B-134).

func TestParseArgsFlagsAnywhere(t *testing.T) {
	want, err := parseArgs([]string{"--jobs", "4", "-o", "out", "db1", "db2"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	want.Log = nil
	for name, args := range map[string][]string{
		"after":   {"db1", "db2", "--jobs", "4", "-o", "out"},
		"between": {"db1", "--jobs", "4", "db2", "-o", "out"},
		"mixed":   {"--jobs", "4", "db1", "-o", "out", "db2"},
		"equals":  {"db1", "db2", "--jobs=4", "--output=out"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseArgs(args, noEnv)
			if err != nil {
				t.Fatalf("parseArgs(%q): %v", args, err)
			}
			got.Log = nil
			if !reflect.DeepEqual(got, want) {
				t.Errorf("parseArgs(%q) = %+v, want %+v", args, got, want)
			}
		})
	}
}

func TestParseArgsTerminator(t *testing.T) {
	got, err := parseArgs([]string{"-o", "out", "db1", "--", "-weird", "--jobs"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"db1", "-weird", "--jobs"}; !reflect.DeepEqual(got.DBs, want) {
		t.Errorf("DBs = %q, want %q", got.DBs, want)
	}
	if got.Source.Jobs != 1 {
		t.Errorf("jobs = %d: a name after -- must not be read as a flag", got.Source.Jobs)
	}
	// The flags before the terminator are still read.
	got, err = parseArgs([]string{"--", "-weird"}, noEnv)
	if err == nil {
		t.Errorf("parseArgs without -o = %+v, want a usage error", got)
	}
}

func TestParseArgsFlagAfterDBStillChecked(t *testing.T) {
	for _, args := range [][]string{
		{"db1", "-o", "out", "--jobs", "0"}, // a bad value after a name is refused
		{"db1", "-o", "out", "--bogus"},     // an unknown flag after a name is refused
		{"db1", "-o"},                       // a flag with no value
		{"db1", "--jobs", "2", "--no-lock"}, // a check that needs flags on both sides of a name
	} {
		if _, err := parseArgs(args, noEnv); err == nil {
			t.Errorf("parseArgs(%q) = nil error, want one", args)
		}
	}
}

func TestParseScanFlagsAnywhere(t *testing.T) {
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	want, err := parseScan([]string{"--mask-rules", rules, "--format", "json", "shop", "blog"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"after":   {"shop", "blog", "--mask-rules", rules, "--format", "json"},
		"between": {"shop", "--mask-rules", rules, "blog", "--format", "json"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseScan(args, noEnv, io.Discard)
			if err != nil {
				t.Fatalf("parseScan(%q): %v", args, err)
			}
			if !reflect.DeepEqual(got.DBs, want.DBs) || got.format != want.format {
				t.Errorf("parseScan(%q) = %+v, want %+v", args, got, want)
			}
		})
	}
	got, err := parseScan([]string{"--mask-rules", rules, "--", "-odd"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-odd"}; !reflect.DeepEqual(got.DBs, want) {
		t.Errorf("DBs = %q, want %q", got.DBs, want)
	}
}

func TestParseScanKFlagsAnywhere(t *testing.T) {
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	want, err := parseScanK([]string{"--mask-rules", rules, "--k", "5", "--format", "json", "shop", "blog"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"after":   {"shop", "blog", "--mask-rules", rules, "--k", "5", "--format", "json"},
		"between": {"shop", "--mask-rules", rules, "--k", "5", "blog", "--format", "json"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseScanK(args, noEnv, io.Discard)
			if err != nil {
				t.Fatalf("parseScanK(%q): %v", args, err)
			}
			if !reflect.DeepEqual(got.DBs, want.DBs) || got.K != want.K || got.format != want.format {
				t.Errorf("parseScanK(%q) = %+v, want %+v", args, got, want)
			}
		})
	}
	got, err := parseScanK([]string{"--mask-rules", rules, "--", "-odd"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-odd"}; !reflect.DeepEqual(got.DBs, want) {
		t.Errorf("DBs = %q, want %q", got.DBs, want)
	}
}

func TestParseCheckFlagsAnywhere(t *testing.T) {
	want, err := parseCheck([]string{"-h", "db.example", "--format", "json", "shop", "blog"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"after":   {"shop", "blog", "-h", "db.example", "--format", "json"},
		"between": {"shop", "-h", "db.example", "blog", "--format", "json"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseCheck(args, noEnv, io.Discard)
			if err != nil {
				t.Fatalf("parseCheck(%q): %v", args, err)
			}
			if !reflect.DeepEqual(got.DBs, want.DBs) || got.format != want.format || got.Source.Host != "db.example" {
				t.Errorf("parseCheck(%q) = %+v, want %+v", args, got, want)
			}
		})
	}
	got, err := parseCheck([]string{"--", "-odd"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-odd"}; !reflect.DeepEqual(got.DBs, want) {
		t.Errorf("DBs = %q, want %q", got.DBs, want)
	}
}

// A refusal in the flags after a name is reported like one before it, and --help
// still exits 0 wherever it is.
func TestRunFlagsAfterDBHelpAndErrors(t *testing.T) {
	for _, args := range [][]string{
		{"db1", "--help"},
		{"scan", "--mask-rules", "x", "db1", "--help"},
		{"scan-k", "db1", "--help"},
		{"check", "db1", "--help"},
	} {
		if code := run(args, noEnv, io.Discard, io.Discard); code != 0 {
			t.Errorf("run(%q) = %d, want 0", args, code)
		}
	}
	// The exit code of a usage error is the one each command already gives.
	for _, tt := range []struct {
		args []string
		want int
	}{
		{[]string{"db1", "--bogus"}, 1},
		{[]string{"check", "db1", "--bogus"}, 2},
	} {
		if code := run(tt.args, noEnv, io.Discard, io.Discard); code != tt.want {
			t.Errorf("run(%q) = %d, want %d", tt.args, code, tt.want)
		}
	}
}
