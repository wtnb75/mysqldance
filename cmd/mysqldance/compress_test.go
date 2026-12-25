package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"mysqldance/internal/dump"
)

// Tests of --compress (B-160). Parsing connects to nothing, so a refusal here
// comes before anything is read.

func TestCompressFlag(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--compress", "none"}, false},
		{[]string{"--compress", "gzip"}, true},
		{[]string{"--compress=gzip", "--rows-per-file", "10", "--file-mode", "0640", "--target", "sqlite"}, true},
	} {
		opt, err := parseArgs(append([]string{"-o", "out", "d"}, c.args...), noEnv)
		if err != nil {
			t.Fatalf("%q: %v", c.args, err)
		}
		if opt.Gzip != c.want {
			t.Errorf("%q: Gzip = %v, want %v", c.args, opt.Gzip, c.want)
		}
	}
}

func TestCompressFlagUsageErrors(t *testing.T) {
	for want, args := range map[string][]string{
		`--compress must be none or gzip, not "zip"`:           {"--compress", "zip"},
		`--compress must be none or gzip, not ""`:              {"--compress="},
		"--compress gzip cannot be combined with --git-commit": {"--compress", "gzip", "--git-commit"},
	} {
		var stderr bytes.Buffer
		_, err := parseArgsTo(append([]string{"-o", "out", "d"}, args...), noEnv, &stderr)
		if !errors.Is(err, errUsage) || !strings.Contains(stderr.String(), want) {
			t.Errorf("%q: err = %v, stderr starts %q, want %q", args, err, strings.SplitN(stderr.String(), "\n", 2)[0], want)
		}
	}
}

// none is the default and changes nothing about the other flags.
func TestCompressNoneAllowsGitAndSummary(t *testing.T) {
	for _, args := range [][]string{{"--git-commit"}, {"--summary"}} {
		if _, err := parseArgs(append([]string{"-o", "out", "d", "--compress", "none"}, args...), noEnv); err != nil {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// The summary reads .gz files through gzip, so gzip and summary go together.
func TestCompressGzipAllowsSummary(t *testing.T) {
	if _, err := parseArgs([]string{"-o", "out", "--compress", "gzip", "--summary", "d"}, noEnv); err != nil {
		t.Errorf("--compress gzip --summary: %v", err)
	}
}

// A compressed file of an earlier dump is named and said to be unread, not given
// counts that look measured.
func TestSummaryShowsUnreadFiles(t *testing.T) {
	sum := dump.Summary{Units: []dump.UnitSummary{{DB: "shop", Kind: "unparsed", Table: "shop.00-schema.sql.gz",
		Status: dump.StatusRemoved, Unread: true, FilesBefore: 1}}}
	var table, jsonl bytes.Buffer
	formatSummaryTable(&table, sum)
	if want := "shop.unparsed.shop.00-schema.sql.gz  (not read)\n"; !strings.HasSuffix(table.String(), want) {
		t.Errorf("table = %q, want it to end with %q", table.String(), want)
	}
	if err := formatSummaryJSON(&jsonl, sum); err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(jsonl.String(), "\n")
	for _, want := range []string{`"table":"shop.00-schema.sql.gz"`, `"exact":false`, `"unread":true`} {
		if !strings.Contains(first, want) {
			t.Errorf("json = %s, want %s", first, want)
		}
	}
}
