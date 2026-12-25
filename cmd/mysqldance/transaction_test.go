package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestNoTransactionFlag(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--no-transaction"}, true},
		{[]string{"--target", "mysql", "--no-transaction"}, true},
	} {
		got, err := parseArgs(append(tt.args, "-o", "out", "db1"), noEnv)
		if err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		if got.NoTransaction != tt.want {
			t.Errorf("%v: NoTransaction = %v, want %v", tt.args, got.NoTransaction, tt.want)
		}
	}
}

// SQLite and PostgreSQL data files always run in one transaction, so the flag
// is refused for them instead of being ignored.
func TestNoTransactionNeedsMySQL(t *testing.T) {
	for _, target := range []string{"sqlite", "postgres", "cockroachdb"} {
		var stderr bytes.Buffer
		_, err := parseArgsTo([]string{"--target", target, "--no-transaction", "-o", "out", "db1"}, noEnv, &stderr)
		if !errors.Is(err, errUsage) {
			t.Errorf("%s: err = %v, want errUsage", target, err)
		}
		if !strings.Contains(stderr.String(), "--no-transaction applies to --target mysql only") {
			t.Errorf("%s: stderr = %s", target, stderr.String())
		}
	}
}
