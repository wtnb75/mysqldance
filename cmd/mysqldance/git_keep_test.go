package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestParseKeepDaily(t *testing.T) {
	got, err := parseArgs([]string{"-o", "d", "--git-commit", "--keep-daily", "7", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git == nil || got.Git.KeepDaily != 7 {
		t.Fatalf("Git = %+v, want KeepDaily 7", got.Git)
	}
	got, err = parseArgs([]string{"-o", "d", "--git-commit", "db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Git.KeepDaily != 0 {
		t.Fatalf("KeepDaily = %d without the flag, want 0 (keep all)", got.Git.KeepDaily)
	}
}

func TestParseKeepDailyUsageErrors(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--keep-daily", "3"}, "--keep-daily needs --git-commit"},
		{[]string{"--git-commit", "--keep-daily", "0"}, "--keep-daily must be 1 or more"},
		{[]string{"--git-commit", "--keep-daily", "-2"}, "--keep-daily must be 1 or more"},
	} {
		var stderr bytes.Buffer
		_, err := parseArgsTo(append(tt.args, "-o", "d", "db"), noEnv, &stderr)
		if !errors.Is(err, errUsage) || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%v: err = %v, stderr = %q, want a usage error saying %q", tt.args, err, stderr.String(), tt.want)
		}
	}
}
