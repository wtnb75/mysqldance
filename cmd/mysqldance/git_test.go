package main

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"mysqldance/internal/dump"
)

func TestParseGitFlags(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "--git-commit", "--git-message", "m", "--git-push", "--git-remote", "up", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || got.Git.Message != "m" || !got.Git.Push || got.Git.Remote != "up" {
		t.Fatalf("Git = %+v", got.Git)
	}
}

func TestParseGitCommitOnly(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "--git-commit", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || got.Git.Push || got.Git.Remote != "origin" || got.Git.Message != "" {
		t.Fatalf("Git = %+v, want a commit-only setting with remote origin and no message", got.Git)
	}
}

func TestParseNoGitGCAggressive(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "--git-commit", "--no-git-gc-aggressive", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || !got.Git.NoGCAggressive {
		t.Fatalf("Git = %+v, want NoGCAggressive", got.Git)
	}
	got, err = parseArgs([]string{"-o", "d", "--git-commit", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || got.Git.NoGCAggressive {
		t.Fatalf("Git = %+v, want aggressive gc by default", got.Git)
	}
}

func TestParseNoGitFlags(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git != nil {
		t.Fatalf("Git = %+v, want nil", got.Git)
	}
}

func TestParseGitFlagsNeedTheirOwners(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--git-push"}, "--git-push needs --git-commit"},
		{[]string{"--git-message", "m"}, "--git-message needs --git-commit"},
		{[]string{"--git-commit", "--git-remote", "up"}, "--git-remote needs --git-push"},
		{[]string{"--no-git-gc-aggressive"}, "--no-git-gc-aggressive needs --git-commit"},
	} {
		var stderr bytes.Buffer
		_, err := parseArgsTo(append(tt.args, "-o", "d", "db"), noEnv, &stderr)
		if !errors.Is(err, errUsage) || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%v: err = %v, stderr = %q, want a usage error saying %q", tt.args, err, stderr.String(), tt.want)
		}
	}
}

func TestParseGitPath(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "--git-commit", "--git-path=/opt/custom/bin/git-2.54.0", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || got.Git.Binary != "/opt/custom/bin/git-2.54.0" {
		t.Fatalf("Git = %+v", got.Git)
	}
}

func TestParseGitPathUsageErrors(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--git-path", "/usr/bin/git"}, "--git-path needs --git-commit"},
		{[]string{"--git-path="}, "--git-path needs --git-commit"},
		{[]string{"--git-commit", "--git-path", "bin/git"}, "--git-path must be an absolute path"},
		{[]string{"--git-commit", "--git-path="}, "--git-path must be an absolute path"},
	} {
		var stderr bytes.Buffer
		_, err := parseArgsTo(append(tt.args, "-o", "d", "db"), noEnv, &stderr)
		if !errors.Is(err, errUsage) || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%v: err = %v, stderr = %q, want a usage error saying %q", tt.args, err, stderr.String(), tt.want)
		}
	}
}

// A directory that cannot hold generations is refused before anything is dumped,
// so the record must not say a dump failed.
func TestLogRunErrorGitPreflight(t *testing.T) {
	var buf bytes.Buffer
	err := fmt.Errorf("wrapped: %w", dump.ErrGitPreflight)
	logRunError(slog.New(slog.NewTextHandler(&buf, nil)), err)
	out := buf.String()
	if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, `msg="git preflight failed"`) ||
		strings.Contains(out, "dump failed") || strings.Contains(out, "in place") {
		t.Fatalf("log = %s", out)
	}
}

// A failed git step comes after the dump is in place, so it is not logged as a
// failed dump.
func TestLogRunErrorGeneration(t *testing.T) {
	var buf bytes.Buffer
	logRunError(slog.New(slog.NewTextHandler(&buf, nil)), fmt.Errorf("%w: boom", dump.ErrGeneration))
	out := buf.String()
	if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, `msg="git generation failed"`) ||
		!strings.Contains(out, "in place") || strings.Contains(out, "dump failed") {
		t.Fatalf("log = %s", out)
	}
}
