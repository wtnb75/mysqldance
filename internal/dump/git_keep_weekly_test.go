package dump

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mysqldance/internal/gitgen"
)

// recordWeek writes a file and records the day with both retentions, as a run
// with --git-push does.
func recordWeek(t *testing.T, dir, day string, keepDaily, keepWeekly int) error {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "a.sql"), []byte("gen "+day+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := gitOptions(Options{OutDir: dir, DBs: []string{"d"}, Git: &gitgen.Options{Push: true, Remote: "origin", KeepDaily: keepDaily, KeepWeekly: keepWeekly}},
		fixedNow(day+"T03:00:00Z")())
	return recordGeneration(context.Background(), g, map[string]bool{"a.sql": true})
}

// The weekly branch follows the week on the remote (with force, since it is cut
// again), and a weekly branch that --keep-weekly dropped is deleted there too.
func TestRecordGenerationPushesAndRemovesWeekly(t *testing.T) {
	isolateGit(t)
	bare, dir := t.TempDir(), t.TempDir()
	runGit(t, bare, "init", "-q", "--bare")
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "remote", "add", "origin", bare)
	remote := func() string {
		return runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	}

	// Two days in week 47, then one in week 48 and one in week 49.
	for _, day := range []string{"2026-11-17", "2026-11-19"} {
		if err := recordWeek(t, dir, day, 10, 2); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := remote(), "daily/2026-11-17\ndaily/2026-11-19\nweekly/2026-W47"; got != want {
		t.Fatalf("remote = %q, want %q", got, want)
	}
	if got, want := runGit(t, bare, "rev-parse", "weekly/2026-W47"), runGit(t, dir, "rev-parse", "weekly/2026-W47"); got != want {
		t.Fatalf("remote weekly %s, local %s: the weekly branch was not sent again", got, want)
	}
	if got, want := runGit(t, bare, "rev-parse", "weekly/2026-W47^{tree}"), runGit(t, bare, "rev-parse", "daily/2026-11-19^{tree}"); got != want {
		t.Fatalf("remote weekly tree %s, newest daily tree %s", got, want)
	}

	for _, day := range []string{"2026-11-24", "2026-12-01"} {
		if err := recordWeek(t, dir, day, 10, 2); err != nil {
			t.Fatal(err)
		}
	}
	want := "daily/2026-11-17\ndaily/2026-11-19\ndaily/2026-11-24\ndaily/2026-12-01\nweekly/2026-W48\nweekly/2026-W49"
	if got := remote(); got != want {
		t.Fatalf("remote = %q, want %q (weekly W47 deleted, dailies kept)", got, want)
	}
}
