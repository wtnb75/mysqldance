package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/maskvalue"
)

// stubMaskValue replaces the run against a server for a test and returns what the
// stub was called with.
func stubMaskValue(t *testing.T, answer string, err error) *maskvalue.Options {
	t.Helper()
	var got maskvalue.Options
	old, oldIn := maskValueExecute, maskValueStdin
	maskValueExecute = func(_ context.Context, opt maskvalue.Options) error {
		got = opt
		if err == nil {
			_, _ = io.WriteString(opt.Out, answer)
		}
		return err
	}
	maskValueStdin = strings.NewReader("a@real.example\n")
	t.Cleanup(func() { maskValueExecute, maskValueStdin = old, oldIn })
	return &got
}

func TestMaskValueIsASubcommandOnlyAsTheFirstArgument(t *testing.T) {
	// A database called mask-value is dumped when the flags come first.
	got, err := parseArgs([]string{"-o", "out", "mask-value"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DBs) != 1 || got.DBs[0] != "mask-value" {
		t.Errorf("DBs = %v, want [mask-value]", got.DBs)
	}
}

func TestParseMaskValue(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	got, err := parseMaskValue([]string{"--mask-rules", rules, "--column", "shop.users.email"}, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Column != "shop.users.email" || got.Rules == nil || got.Salt != nil {
		t.Errorf("options = %+v", got)
	}
	salt := writeFile(t, "salt", "0123456789abcdef-test-salt\n", 0o600)
	got, err = parseMaskValue([]string{"--mask-rules", rules, "--column", "shop.users.email", "--salt-file", salt}, noEnv, io.Discard)
	if err != nil || got.Salt == nil {
		t.Errorf("salt: %+v, %v", got, err)
	}
}

func TestParseMaskValueRefusals(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	for name, args := range map[string][]string{
		"no rules":      {"--column", "shop.users.email"},
		"no column":     {"--mask-rules", rules},
		"bad column":    {"--mask-rules", rules, "--column", "users.email"},
		"table only":    {"--mask-rules", rules, "--column", "shop.users"},
		"an argument":   {"--mask-rules", rules, "--column", "shop.users.email", "shop"},
		"output flag":   {"--mask-rules", rules, "--column", "shop.users.email", "-o", "out"},
		"missing rules": {"--mask-rules", filepath.Join(t.TempDir(), "none.yaml"), "--column", "shop.users.email"},
		"short salt":    {"--mask-rules", rules, "--column", "shop.users.email", "--salt-file", writeFile(t, "salt", "short", 0o600)},
		"bad ssl":       {"--mask-rules", rules, "--column", "shop.users.email", "--ssl-mode", "maybe"},
		"bad context":   {"--mask-rules", rules, "--column", "shop.users.email", "--mask-context", "a b"},
	} {
		t.Run(name, func(t *testing.T) {
			var errOut bytes.Buffer
			if _, err := parseMaskValue(args, noEnv, &errOut); err == nil {
				t.Errorf("accepted %v", args)
			}
		})
	}
}

// The output may go anywhere (the person who gives the values is the one who
// gets the answer), so a buffer, which is not a terminal, is written to without
// any flag.
func TestRunMaskValueWritesToANonTerminal(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	got := stubMaskValue(t, "x@example.com\n", nil)
	var out, errOut bytes.Buffer
	code := run([]string{"mask-value", "--mask-rules", rules, "--column", "shop.users.email"}, noEnv, &out, &errOut)
	if code != maskValueOK || out.String() != "x@example.com\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	if got.Column != "shop.users.email" || got.In == nil {
		t.Errorf("options = %+v", got)
	}
}

func TestRunMaskValueFailure(t *testing.T) {
	rules := writeFile(t, "rules.yaml", previewRules, 0o600)
	stubMaskValue(t, "", errors.New("line 3: the value is not valid UTF-8"))
	var out, errOut bytes.Buffer
	code := run([]string{"mask-value", "--mask-rules", rules, "--column", "shop.users.email"}, noEnv, &out, &errOut)
	if code != maskValueCannotRun || out.Len() != 0 || !strings.Contains(errOut.String(), "line 3") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestParseMaskValueContext(t *testing.T) {
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	salt := writeFile(t, "salt", "0123456789abcdef\n", 0o600)
	args := []string{"--mask-rules", rules, "--column", "shop.users.email", "--salt-file", salt}
	plain, err := parseMaskValue(args, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseMaskValue(append(args, "--mask-context", "staging-a"), noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	dumped, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", salt, "--mask-context", "staging-a", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Salt.Bytes(), dumped.MaskSalt.Bytes()) || bytes.Equal(got.Salt.Bytes(), plain.Salt.Bytes()) {
		t.Error("mask-value does not derive the salt as a dump does")
	}
}
