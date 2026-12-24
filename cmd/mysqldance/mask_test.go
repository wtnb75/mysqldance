package main

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mysqldance/internal/dump"
)

const goodRules = "version: 1\nrules:\n  shop.users.email:\n    use: nullify\n"

func writeFile(t *testing.T, name, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseArgsMaskRules(t *testing.T) {
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	got, err := parseArgs([]string{"--mask-rules", rules, "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mask == nil || len(got.Mask.Entries) != 1 {
		t.Fatalf("Mask = %+v", got.Mask)
	}
	// fixed and nullify need no salt, so none is needed to run.
	if got.MaskSalt != nil {
		t.Error("a salt appeared from nowhere")
	}
	got, err = parseArgs([]string{"-o", "out", "d"}, noEnv)
	if err != nil || got.Mask != nil {
		t.Fatalf("without --mask-rules: Mask = %v, err = %v", got.Mask, err)
	}
}

// Every command that reads --mask-rules gets the directory of the rule file as
// written, so that a path with "link/.." resolves the files the way the system
// opens them (B-294).
func TestMaskRulesDirAsWrittenForEveryCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folds .. before it follows a link")
	}
	root := t.TempDir()
	for _, d := range []string{"here", filepath.Join("real", "dir")} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("..", "real", "dir"), filepath.Join(root, "here", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real", "r.yaml"), []byte(goodRules), 0o600); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	written := strings.Join([]string{root, "here", "link", "..", "r.yaml"}, sep)
	wantDir := strings.Join([]string{root, "here", "link", ".."}, sep)

	dumpOpt, err := parseArgs([]string{"--mask-rules", written, "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	previewOpt, err := parseMaskPreview([]string{"--mask-rules", written, "--table", "shop.users"}, noEnv, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("mask-preview: %v", err)
	}
	valueOpt, err := parseMaskValue([]string{"--mask-rules", written, "--column", "shop.users.email"}, noEnv, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("mask-value: %v", err)
	}
	for name, dir := range map[string]string{
		"dump":         dumpOpt.Mask.Dir,
		"mask-preview": previewOpt.Rules.Dir,
		"mask-value":   valueOpt.Rules.Dir,
	} {
		if dir != wantDir {
			t.Errorf("%s: Dir = %q, want %q", name, dir, wantDir)
		}
	}
}

func TestParseArgsMaskRulesErrors(t *testing.T) {
	bad := writeFile(t, "bad.yaml", "version: 1\nrules:\n  shop.users.email:\n    use: nope\n", 0o600)
	if _, err := parseArgs([]string{"--mask-rules", bad, "-o", "out", "d"}, noEnv); err == nil || !strings.Contains(err.Error(), `unknown transform "nope"`) {
		t.Errorf("a bad rule file: err = %v", err)
	}
	if _, err := parseArgs([]string{"--mask-rules", filepath.Join(t.TempDir(), "none.yaml"), "-o", "out", "d"}, noEnv); err == nil {
		t.Error("a missing rule file was accepted")
	}
}

func TestParseArgsStrictColumns(t *testing.T) {
	// Without rules there is nothing to be strict about: a usage error.
	_, err := parseArgs([]string{"--strict-columns", "-o", "out", "d"}, noEnv)
	if !errors.Is(err, errUsage) {
		t.Fatalf("err = %v, want a usage error", err)
	}
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	got, err := parseArgs([]string{"--mask-rules", rules, "--strict-columns", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !got.StrictColumns {
		t.Error("StrictColumns is not set")
	}
	got, err = parseArgs([]string{"--mask-rules", rules, "-o", "out", "d"}, noEnv)
	if err != nil || got.StrictColumns {
		t.Fatalf("by default StrictColumns = %v, err = %v; want off", got.StrictColumns, err)
	}
}

func TestParseArgsStrictRules(t *testing.T) {
	// Without rules there is nothing to be strict about: a usage error.
	_, err := parseArgs([]string{"--strict-rules", "-o", "out", "d"}, noEnv)
	if !errors.Is(err, errUsage) {
		t.Fatalf("err = %v, want a usage error", err)
	}
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	got, err := parseArgs([]string{"--mask-rules", rules, "--strict-rules", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !got.StrictRules {
		t.Error("StrictRules is not set")
	}
	got, err = parseArgs([]string{"--mask-rules", rules, "-o", "out", "d"}, noEnv)
	if err != nil || got.StrictRules {
		t.Fatalf("by default StrictRules = %v, err = %v; want off", got.StrictRules, err)
	}
}

// A dump that is complete and in place but has a rule that matched no row is not
// logged as a failed dump: the exit code is 1, the record says what happened.
func TestLogRunError(t *testing.T) {
	for _, tt := range []struct {
		name, want, wantNot string
		err                 error
	}{
		{"failure", `msg="dump failed"`, "in place", errors.New("boom")},
		{"unused rule", `msg="masking rule matched no row"`, "dump failed", fmt.Errorf("--strict-rules: %w: 1 rule(s)", dump.ErrUnusedRules)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			logRunError(slog.New(slog.NewTextHandler(&buf, nil)), tt.err)
			out := buf.String()
			if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, tt.want) || strings.Contains(out, tt.wantNot) {
				t.Errorf("log = %s, want %s and not %s", out, tt.want, tt.wantNot)
			}
		})
	}
}

// Without rules a salt is for the @mask: tags of column comments (B-194): the
// flag is accepted, and Run refuses it when no tag uses it.
func TestParseArgsSaltFileWithoutRulesIsForTags(t *testing.T) {
	salt := writeFile(t, "salt", "0123456789abcdef\n", 0o600)
	cfg, err := parseArgs([]string{"--salt-file", salt, "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaskSalt == nil || !cfg.MaskSaltGiven || cfg.Mask != nil {
		t.Errorf("salt = %v, given = %v, mask = %v", cfg.MaskSalt, cfg.MaskSaltGiven, cfg.Mask)
	}
	short := writeFile(t, "short", "tooshort\n", 0o600)
	if _, err := parseArgs([]string{"--salt-file", short, "-o", "out", "d"}, noEnv); err == nil || !strings.Contains(err.Error(), "at least 16 bytes") {
		t.Errorf("a short salt file: err = %v", err)
	}
}

// A salt that is given is checked even when no transform uses it; the one from
// the environment is ignored when there are no rules.
func TestParseArgsSaltIsAlwaysChecked(t *testing.T) {
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	short := writeFile(t, "short", "tooshort\n", 0o600)
	if _, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", short, "-o", "out", "d"}, noEnv); err == nil || !strings.Contains(err.Error(), "at least 16 bytes") {
		t.Errorf("a short salt file: err = %v", err)
	}
	env := func(k string) string {
		if k == "MYSQLDANCE_SALT" {
			return "tooshort"
		}
		return ""
	}
	if _, err := parseArgs([]string{"--mask-rules", rules, "-o", "out", "d"}, env); err == nil || !strings.Contains(err.Error(), "at least 16 bytes") {
		t.Errorf("a short salt in the environment: err = %v", err)
	}
	if _, err := parseArgs([]string{"-o", "out", "d"}, env); err != nil {
		t.Errorf("the environment salt without rules: %v", err)
	}
	good := writeFile(t, "good", "0123456789abcdef\n", 0o600)
	got, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", good, "-o", "out", "d"}, noEnv)
	if err != nil || got.MaskSalt == nil {
		t.Fatalf("MaskSalt = %v, err = %v", got.MaskSalt, err)
	}
	if runtime.GOOS != "windows" {
		open := writeFile(t, "open", "0123456789abcdef\n", 0o644)
		if err := os.Chmod(open, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", open, "-o", "out", "d"}, noEnv); err == nil {
			t.Error("a salt file that others can read was accepted")
		}
	}
}

// B-199: --mask-context derives the salt of the run, in a dump and in
// mask-preview alike; a bad name is refused before anything is touched.
func TestParseArgsMaskContext(t *testing.T) {
	salt := writeFile(t, "salt", "0123456789abcdef\n", 0o600)
	rules := writeFile(t, "rules.yaml", goodRules, 0o600)
	plain, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", salt, "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	a, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", salt, "--mask-context", "staging-a", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	b, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", salt, "--mask-context", "staging-b", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if a.MaskContext != "staging-a" || a.MaskSalt == nil {
		t.Fatalf("context = %q, salt = %v", a.MaskContext, a.MaskSalt)
	}
	if bytes.Equal(a.MaskSalt.Bytes(), plain.MaskSalt.Bytes()) || bytes.Equal(a.MaskSalt.Bytes(), b.MaskSalt.Bytes()) {
		t.Error("the context did not change the salt")
	}
	// Without rules the salt is for the tags: the context applies there too.
	tags, err := parseArgs([]string{"--salt-file", salt, "--mask-context", "staging-a", "-o", "out", "d"}, noEnv)
	if err != nil || !bytes.Equal(tags.MaskSalt.Bytes(), a.MaskSalt.Bytes()) {
		t.Errorf("tags: err = %v", err)
	}
	// With no salt at all it is only noted, for Run to warn about.
	none, err := parseArgs([]string{"--mask-context", "x", "-o", "out", "d"}, noEnv)
	if err != nil || none.MaskContext != "x" || none.MaskSalt != nil {
		t.Errorf("no salt: err = %v, %+v", err, none.MaskContext)
	}
	for _, bad := range []string{"", strings.Repeat("a", 65), "a b", "a.b"} {
		if _, err := parseArgs([]string{"--mask-rules", rules, "--salt-file", salt, "--mask-context=" + bad, "-o", "out", "d"}, noEnv); err == nil || !strings.Contains(err.Error(), "--mask-context") {
			t.Errorf("name %q: err = %v", bad, err)
		}
		// A bad name alone (no rules, no salt) is refused too.
		if _, err := parseArgs([]string{"--mask-context=" + bad, "-o", "out", "d"}, noEnv); err == nil || !strings.Contains(err.Error(), "--mask-context") {
			t.Errorf("name %q alone: err = %v", bad, err)
		}
	}
}
