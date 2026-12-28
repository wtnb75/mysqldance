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
		{"gzip", []string{"--compress", "gzip"}, "--compress"},
		{"archive", []string{"--archive", "tar"}, "--archive"},
		{"summary", []string{"--summary"}, "--summary"},
		{"summary format", []string{"--summary", "--summary-format", "json"}, "--summary"},
		{"mask rules", []string{"--mask-rules", "rules.yml"}, "--mask-rules"},
		{"salt file", []string{"--salt-file", "salt"}, "--salt-file"},
		{"mask context", []string{"--mask-context", "prod"}, "--mask-context"},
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

// --format jsonl ignores MYSQLDANCE_SALT: masking is refused with JSON Lines,
// and the environment salt must not turn a valid run into a masking error.
func TestParseArgsFormatJSONLIgnoresEnvSalt(t *testing.T) {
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
	if got.MaskSalt != nil || got.MaskSaltGiven {
		t.Errorf("MaskSalt = %v, given = %v; want none with --format jsonl", got.MaskSalt, got.MaskSaltGiven)
	}
	// The SQL format still takes the environment salt for the column tags.
	got, err = parseArgs([]string{"-o", "out", "db1"}, env)
	if err != nil {
		t.Fatalf("parseArgs without --format: %v", err)
	}
	if got.MaskSalt == nil {
		t.Error("MaskSalt = nil without --format, want the environment salt")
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
