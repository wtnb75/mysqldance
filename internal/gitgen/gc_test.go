package gitgen

import (
	"os"
	"strings"
	"testing"
)

// The recording runs "git gc" after every generation: with --aggressive by
// default, and plain when NoGCAggressive is set (B-295).
func TestCommitGCArguments(t *testing.T) {
	isolateGit(t)
	for name, tt := range map[string]struct {
		noAggressive bool
		want         string
	}{
		"default": {false, "gc -q --aggressive --prune=now"},
		"plain":   {true, "gc -q --prune=now"},
	} {
		t.Run(name, func(t *testing.T) {
			bin, record := wrapGit(t)
			dir := t.TempDir()
			writeFile(t, dir, "a.sql", "x\n")
			o := opts(dir, "2026-11-28T03:00:00Z")
			o.Binary = bin
			o.NoGCAggressive = tt.noAggressive
			commit(t, o, "a.sql")
			calls, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			for line := range strings.SplitSeq(string(calls), "\n") {
				f := strings.Fields(line)
				if len(f) >= 3 && f[0] == "-C" && f[2] == "gc" {
					got = strings.Join(f[2:], " ")
				}
			}
			if got != tt.want {
				t.Errorf("gc = %q, want %q\ncalls:\n%s", got, tt.want, calls)
			}
		})
	}
}
