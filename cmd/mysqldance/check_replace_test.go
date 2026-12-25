package main

import (
	"io"
	"testing"
)

func TestParseCheckReplaceUnmappable(t *testing.T) {
	got, err := parseCheck([]string{"shop"}, noEnv, io.Discard)
	if err != nil || got.ReplaceUnmappable {
		t.Fatalf("default: %v, %v", got.ReplaceUnmappable, err)
	}
	// Accepted with every target, as the dump accepts it.
	for _, target := range []string{targetMySQL, targetSQLite, targetPostgres, targetCockroachDB} {
		got, err := parseCheck([]string{"--target", target, "shop", "--replace-unmappable"}, noEnv, io.Discard)
		if err != nil || !got.ReplaceUnmappable {
			t.Errorf("--target %s: %v, %v", target, got.ReplaceUnmappable, err)
		}
	}
}
