package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/maskpreview"
)

const previewRules = "version: 1\nrules:\n  shop.users.email:\n    use: fixed\n    value: x@example.com\n"

// stubPreview replaces the run against a server for a test. It returns what the
// stub was called with.
func stubPreview(t *testing.T, out []maskpreview.TablePreview, err error) *maskpreview.Options {
	t.Helper()
	var got maskpreview.Options
	old := maskPreviewExecute
	maskPreviewExecute = func(_ context.Context, opt maskpreview.Options) ([]maskpreview.TablePreview, error) {
		got = opt
		return out, err
	}
	t.Cleanup(func() { maskPreviewExecute = old })
	return &got
}

func TestMaskPreviewIsASubcommandOnlyAsTheFirstArgument(t *testing.T) {
	// A database called mask-preview is dumped when the flags come first.
	got, err := parseArgs([]string{"-o", "out", "mask-preview"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DBs) != 1 || got.DBs[0] != "mask-preview" {
		t.Errorf("DBs = %v, want [mask-preview]", got.DBs)
	}
}

func TestParseMaskPreview(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	got, err := parseMaskPreview([]string{"--mask-rules", rules, "--table", "shop.users", "--table", "shop.orders", "--rows", "3", "--yes"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows != 3 || strings.Join(got.Tables, ",") != "shop.users,shop.orders" || got.Rules == nil || !got.yes || got.Salt != nil {
		t.Errorf("options = %+v", got)
	}
	// The default is 5 rows, and the output is not confirmed.
	got, err = parseMaskPreview([]string{"--mask-rules", rules, "--table", "shop.users"}, noEnv, io.Discard)
	if err != nil || got.Rows != 5 || got.yes {
		t.Errorf("defaults: %+v, %v", got, err)
	}
	// A salt is read when it is given, and checked.
	salt := writeFile(t, "salt", "0123456789abcdef-test-salt\n", 0o600)
	got, err = parseMaskPreview([]string{"--mask-rules", rules, "--table", "shop.users", "--salt-file", salt}, noEnv, io.Discard)
	if err != nil || got.Salt == nil {
		t.Errorf("salt: %+v, %v", got, err)
	}
}

func TestParseMaskPreviewRefusals(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	for name, args := range map[string][]string{
		"no rules":      {"--table", "shop.users"},
		"no table":      {"--mask-rules", rules},
		"bad table":     {"--mask-rules", rules, "--table", "users"},
		"rows zero":     {"--mask-rules", rules, "--table", "shop.users", "--rows", "0"},
		"rows negative": {"--mask-rules", rules, "--table", "shop.users", "--rows", "-1"},
		"a database":    {"--mask-rules", rules, "--table", "shop.users", "shop"},
		"output flag":   {"--mask-rules", rules, "--table", "shop.users", "-o", "out"},
		"missing rules": {"--mask-rules", filepath.Join(t.TempDir(), "none.yaml"), "--table", "shop.users"},
		"short salt":    {"--mask-rules", rules, "--table", "shop.users", "--salt-file", writeFile(t, "salt", "short", 0o600)},
		"bad ssl":       {"--mask-rules", rules, "--table", "shop.users", "--ssl-mode", "maybe"},
	} {
		t.Run(name, func(t *testing.T) {
			var errOut bytes.Buffer
			if _, err := parseMaskPreview(args, noEnv, &errOut); err == nil {
				t.Errorf("accepted %v", args)
			}
		})
	}
}

var previewOut = []maskpreview.TablePreview{{Table: "shop.users", Rows: [][]maskpreview.Cell{{
	{Column: "shop.users.email", Before: "'a@real.example'", After: "'x@example.com'"},
}}}}

// Output that is not a terminal is refused without --yes, before the server is
// asked and before anything is written; with --yes it is written.
func TestRunMaskPreviewNeedsATerminalOrYes(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	args := []string{"mask-preview", "--mask-rules", rules, "--table", "shop.users"}

	called := stubPreview(t, previewOut, nil)
	var out, errOut bytes.Buffer
	if code := run(args, noEnv, &out, &errOut); code != maskPreviewCannotRun {
		t.Errorf("exit = %d, want %d", code, maskPreviewCannotRun)
	}
	if out.Len() != 0 {
		t.Errorf("output without --yes: %q", out.String())
	}
	if called.Tables != nil {
		t.Error("the server was asked before the output was checked")
	}
	if !strings.Contains(errOut.String(), "--yes") || strings.Contains(errOut.String(), "real.example") {
		t.Errorf("stderr = %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(append(args, "--yes"), noEnv, &out, &errOut); code != maskPreviewOK {
		t.Fatalf("exit = %d, stderr %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "shop.users.email\t'a@real.example'\t'x@example.com'") {
		t.Errorf("output = %q", out.String())
	}

	// A terminal needs no --yes.
	tty := &termBuffer{tty: true, cols: 80}
	if code := run(args, noEnv, tty, &errOut); code != maskPreviewOK || !strings.Contains(tty.String(), "real.example") {
		t.Errorf("terminal: exit %d, output %q", code, tty.String())
	}
}

// A failure is reported on standard error, with no value in it, and nothing goes
// to standard output.
func TestRunMaskPreviewFailure(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	stubPreview(t, nil, errors.New("table shop.nope does not exist"))
	var out, errOut bytes.Buffer
	code := run([]string{"mask-preview", "--yes", "--mask-rules", rules, "--table", "shop.nope"}, noEnv, &out, &errOut)
	if code != maskPreviewCannotRun || out.Len() != 0 || !strings.Contains(errOut.String(), "shop.nope does not exist") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestParseMaskPreviewContext(t *testing.T) {
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	salt := writeFile(t, "salt", "0123456789abcdef\n", 0o600)
	args := []string{"--mask-rules", rules, "--table", "shop.users", "--salt-file", salt}
	plain, err := parseMaskPreview(args, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseMaskPreview(append(args, "--mask-context", "staging-a"), noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	dumped, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", salt, "--mask-context", "staging-a", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Salt.Bytes(), dumped.MaskSalt.Bytes()) || bytes.Equal(got.Salt.Bytes(), plain.Salt.Bytes()) {
		t.Error("mask-preview does not derive the salt as a dump does")
	}
	if _, err := parseMaskPreview(append(args, "--mask-context", "a b"), noEnv, io.Discard); err == nil || !strings.Contains(err.Error(), "--mask-context") {
		t.Errorf("bad name: err = %v", err)
	}
}
