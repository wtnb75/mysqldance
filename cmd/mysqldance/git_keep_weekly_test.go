package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestParseKeepWeekly(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "--git-commit", "--keep-weekly", "8", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || got.Git.KeepWeekly != 8 || got.Git.KeepDaily != 0 {
		t.Fatalf("Git = %+v, want KeepWeekly 8 and KeepDaily 0", got.Git)
	}
	got, err = parseArgs([]string{"-o", "d", "--git-commit", "--keep-daily", "3", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git.KeepWeekly != 0 {
		t.Fatalf("KeepWeekly = %d without the flag, want 0 (no weekly branch)", got.Git.KeepWeekly)
	}
}

func TestParseKeepWeeklyUsageErrors(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--keep-weekly", "3"}, "--keep-weekly needs --git-commit"},
		{[]string{"--git-commit", "--keep-weekly", "0"}, "--keep-weekly must be 1 or more"},
		{[]string{"--git-commit", "--keep-weekly", "-2"}, "--keep-weekly must be 1 or more"},
	} {
		var stderr bytes.Buffer
		_, err := parseArgsTo(append(tt.args, "-o", "d", "db"), noEnv, &stderr)
		if !errors.Is(err, errUsage) || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%v: err = %v, stderr = %q, want a usage error saying %q", tt.args, err, stderr.String(), tt.want)
		}
	}
}
