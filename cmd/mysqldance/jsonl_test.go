package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/writer"
)

// --format jsonl selects the JSON Lines writer and leaves the SQL options to it.
func TestParseArgsFormatJSONL(t *testing.T) {
	got, err := parseArgs([]string{"--format", "jsonl", "--rows-per-file", "10", "-o", "out", "db1"}, noEnv)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if _, ok := got.Writer.(*writer.JSONL); !ok {
		t.Errorf("Writer = %T, want *writer.JSONL", got.Writer)
	}
	if got.Data != (datafile.Options{}) {
		t.Errorf("Data = %+v, want zero when Writer is set", got.Data)
	}
	// --format sql is the default and keeps the MySQL writer.
	got, err = parseArgs([]string{"--format", "sql", "-o", "out", "db1"}, noEnv)
	if err != nil {
		t.Fatalf("parseArgs --format sql: %v", err)
	}
	if got.Writer != nil {
		t.Errorf("Writer = %T with --format sql, want nil (the default MySQL writer)", got.Writer)
	}
}

// The options not yet supported combine with --format jsonl as usage errors.
func TestParseArgsFormatJSONLUsageErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"unknown format", []string{"--format", "csv"}, "--format must be sql or jsonl"},
		{"empty format", []string{"--format", ""}, "--format must be sql or jsonl"},
		{"explicit target", []string{"--target", "mysql"}, "--target cannot be combined with --format jsonl"},
		{"other target", []string{"--target", "sqlite"}, "--target cannot be combined with --format jsonl"},
		{"rows per insert", []string{"--rows-per-insert", "100"}, "--rows-per-insert"},
		{"max insert bytes", []string{"--max-insert-bytes", "1000"}, "--max-insert-bytes"},
		{"no transaction", []string{"--no-transaction"}, "--no-transaction"},
		{"replace unmappable", []string{"--replace-unmappable"}, "--replace-unmappable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			args := append([]string{"--format", "jsonl"}, append(tt.args, "-o", "out", "db1")...)
			_, err := parseArgsTo(args, noEnv, &stderr)
			if !errors.Is(err, errUsage) {
				t.Errorf("%q: err = %v, want errUsage", args, err)
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("%q: stderr does not contain %q:\n%s", args, tt.want, stderr.String())
			}
		})
	}
}

// --format jsonl accepts the options that do apply to it.
func TestParseArgsFormatJSONLAllowed(t *testing.T) {
	args := []string{"--format", "jsonl", "--rows-per-file", "5", "--git-commit", "--case-safe-names",
		"--latin1-as", "db1.t.c=cp932", "--definer", "keep", "--sql-security", "invoker", "-o", "out", "db1"}
	if _, err := parseArgs(args, noEnv); err != nil {
		t.Errorf("parseArgs(%q): %v", args, err)
	}
}

// --summary and --summary-format work with --format jsonl (B-301).
func TestParseArgsFormatJSONLSummary(t *testing.T) {
	for _, tt := range []struct {
		args   []string
		format string
	}{
		{[]string{"--summary"}, summaryTable},
		{[]string{"--summary", "--summary-format", "table"}, summaryTable},
		{[]string{"--summary", "--summary-format", "json"}, summaryJSON},
	} {
		args := append([]string{"--format", "jsonl"}, append(tt.args, "-o", "out", "db1")...)
		var stderr bytes.Buffer
		var cfg summaryConfig
		got, err := parseArgsInto(args, noEnv, &stderr, &cfg)
		if err != nil {
			t.Errorf("parseArgsInto(%q): %v\n%s", args, err, stderr.String())
			continue
		}
		if !cfg.enabled || cfg.format != tt.format {
			t.Errorf("parseArgsInto(%q): cfg = %+v, want enabled format %q", args, cfg, tt.format)
		}
		if _, ok := got.Writer.(*writer.JSONL); !ok {
			t.Errorf("parseArgsInto(%q): Writer = %T, want *writer.JSONL", args, got.Writer)
		}
	}
	// --summary-format still needs --summary with JSON Lines too.
	var stderr bytes.Buffer
	var cfg summaryConfig
	if _, err := parseArgsInto([]string{"--format", "jsonl", "--summary-format", "json", "-o", "out", "db1"}, noEnv, &stderr, &cfg); !errors.Is(err, errUsage) {
		t.Errorf("--summary-format without --summary: err = %v, want errUsage", err)
	}
}

// --compress gzip and --archive tar work with --format jsonl (B-300).
func TestParseArgsFormatJSONLCompressAndArchive(t *testing.T) {
	for _, tt := range []struct {
		args        []string
		wantGzip    bool
		wantArchive bool
	}{
		{[]string{"--compress", "gzip"}, true, false},
		{[]string{"--archive", "tar"}, false, true},
	} {
		args := append([]string{"--format", "jsonl"}, append(tt.args, "-o", "out", "db1")...)
		got, err := parseArgs(args, noEnv)
		if err != nil {
			t.Errorf("parseArgs(%q): %v", args, err)
			continue
		}
		if got.Gzip != tt.wantGzip || got.Archive != tt.wantArchive {
			t.Errorf("parseArgs(%q): Gzip = %v, Archive = %v; want %v, %v", args, got.Gzip, got.Archive, tt.wantGzip, tt.wantArchive)
		}
		if _, ok := got.Writer.(*writer.JSONL); !ok {
			t.Errorf("parseArgs(%q): Writer = %T, want *writer.JSONL", args, got.Writer)
		}
	}
}

// The combinations refused with --format jsonl are the same as with SQL.
func TestParseArgsFormatJSONLCombinationsLikeSQL(t *testing.T) {
	for _, args := range [][]string{
		{"--compress", "gzip", "--git-commit"},
		{"--archive", "tar", "--git-commit"},
		{"--archive", "tar", "--compress", "gzip"},
		{"--archive", "tar", "--summary"},
	} {
		run := func(format string) error {
			var stderr bytes.Buffer
			a := append([]string{"--format", format}, append(args, "-o", "out", "db1")...)
			_, err := parseArgsTo(a, noEnv, &stderr)
			if err == nil {
				return nil
			}
			if !errors.Is(err, errUsage) {
				t.Fatalf("%s %q: err = %v, want errUsage", format, args, err)
			}
			return errors.New(stderr.String())
		}
		sqlErr, jsonlErr := run("sql"), run("jsonl")
		if (sqlErr == nil) != (jsonlErr == nil) || (sqlErr != nil && firstLine(sqlErr.Error()) != firstLine(jsonlErr.Error())) {
			t.Errorf("%q: sql error = %v, jsonl error = %v; want the same refusal", args, sqlErr, jsonlErr)
		}
	}
}

// firstLine returns the first line of a usage message (the message itself).
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// --format jsonl takes the environment salt for the @mask: tags of column
// comments as --format sql does (B-299).
func TestParseArgsFormatJSONLTakesEnvSalt(t *testing.T) {
	env := func(k string) string {
		if k == "MYSQLDANCE_SALT" {
			return "0123456789abcdef"
		}
		return ""
	}
	got, err := parseArgs([]string{"--format", "jsonl", "-o", "out", "db1"}, env)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	sqlGot, err := parseArgs([]string{"-o", "out", "db1"}, env)
	if err != nil {
		t.Fatalf("parseArgs without --format: %v", err)
	}
	if got.MaskSalt == nil || sqlGot.MaskSalt == nil || !bytes.Equal(got.MaskSalt.Bytes(), sqlGot.MaskSalt.Bytes()) ||
		got.MaskSaltGiven != sqlGot.MaskSaltGiven {
		t.Errorf("jsonl salt = %v, given = %v; sql salt = %v, given = %v",
			got.MaskSalt, got.MaskSaltGiven, sqlGot.MaskSalt, sqlGot.MaskSaltGiven)
	}
}

// The masking flags work with --format jsonl and set the same options as with
// --format sql (B-299).
func TestParseArgsFormatJSONLMaskFlags(t *testing.T) {
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	salt := writeFile(t, "salt", "0123456789abcdef\n", 0o600)
	args := []string{"--mask-rules", rules, "--salt-file", salt, "--mask-context", "prod",
		"--strict-columns", "--strict-rules", "-o", "out", "shop"}
	sqlGot, err := parseArgs(args, noEnv)
	if err != nil {
		t.Fatalf("parseArgs --format sql: %v", err)
	}
	jsonGot, err := parseArgs(append([]string{"--format", "jsonl"}, args...), noEnv)
	if err != nil {
		t.Fatalf("parseArgs --format jsonl: %v", err)
	}
	if jsonGot.Mask == nil || sqlGot.Mask == nil || jsonGot.Mask.Hash != sqlGot.Mask.Hash {
		t.Fatalf("Mask = %v, sql Mask = %v", jsonGot.Mask, sqlGot.Mask)
	}
	if jsonGot.MaskSalt == nil || sqlGot.MaskSalt == nil || !bytes.Equal(jsonGot.MaskSalt.Bytes(), sqlGot.MaskSalt.Bytes()) {
		t.Errorf("MaskSalt = %v, sql MaskSalt = %v", jsonGot.MaskSalt, sqlGot.MaskSalt)
	}
	if jsonGot.MaskSaltGiven != sqlGot.MaskSaltGiven || jsonGot.MaskContext != sqlGot.MaskContext ||
		jsonGot.StrictColumns != sqlGot.StrictColumns || jsonGot.StrictRules != sqlGot.StrictRules {
		t.Errorf("jsonl = %+v, sql = %+v", jsonGot, sqlGot)
	}
	if _, ok := jsonGot.Writer.(*writer.JSONL); !ok {
		t.Errorf("Writer = %T, want *writer.JSONL", jsonGot.Writer)
	}
	// Without rules the salt is for the tags, as with SQL.
	tags, err := parseArgs([]string{"--format", "jsonl", "--salt-file", salt, "-o", "out", "d"}, noEnv)
	if err != nil || tags.MaskSalt == nil || !tags.MaskSaltGiven || tags.Mask != nil {
		t.Errorf("jsonl salt without rules: Mask = %v, MaskSalt = %v, given = %v, err = %v", tags.Mask, tags.MaskSalt, tags.MaskSaltGiven, err)
	}
}

func TestUsageShowsFormat(t *testing.T) {
	var out, errOut bytes.Buffer
	run([]string{"--help"}, noEnv, &out, &errOut)
	help := out.String() + errOut.String()
	if !strings.Contains(help, "--format FORMAT") || !strings.Contains(help, "jsonl") {
		t.Errorf("help does not name --format and jsonl:\n%s", help)
	}
}
