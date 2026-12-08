package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests of --archive (B-161). Parsing connects to nothing, so a refusal here
// comes before anything is read.

func TestArchiveFlag(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--archive", "none"}, false},
		{[]string{"--archive", "tar"}, true},
		{[]string{"--archive=tar", "--compress", "none", "--file-mode", "0600", "--dir-mode", "0700", "--target", "sqlite"}, true},
	} {
		opt, err := parseArgs(append([]string{"-o", "dump.tar", "d"}, c.args...), noEnv)
		if err != nil {
			t.Fatalf("%q: %v", c.args, err)
		}
		if opt.Archive != c.want {
			t.Errorf("%q: Archive = %v, want %v", c.args, opt.Archive, c.want)
		}
	}
}

func TestArchiveFlagUsageErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[string][]string{
		`--archive must be none or tar, not "zip"`:           {"-o", "dump.tar", "--archive", "zip"},
		`--archive must be none or tar, not ""`:              {"-o", "dump.tar", "--archive="},
		"--archive tar cannot be combined with --git-commit": {"-o", "dump.tar", "--archive", "tar", "--git-commit"},
		"--archive tar cannot be combined with --compress":   {"-o", "dump.tar", "--archive", "tar", "--compress", "gzip"},
		"--archive tar cannot be combined with --summary":    {"-o", "dump.tar", "--archive", "tar", "--summary"},
		"not a regular file":                                 {"-o", dir, "--archive", "tar"},
		"names a directory":                                  {"-o", "dump.tar/", "--archive", "tar"},
		"not a directory":                                    {"-o", file},
	} {
		var stderr bytes.Buffer
		_, err := parseArgsTo(append(args, "d"), noEnv, &stderr)
		first := strings.SplitN(stderr.String(), "\n", 2)[0]
		if !errors.Is(err, errUsage) || !strings.Contains(first, want) {
			t.Errorf("%q: err = %v, stderr starts %q, want %q", args, err, first, want)
		}
	}
}
