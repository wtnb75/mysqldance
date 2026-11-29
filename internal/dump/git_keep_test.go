package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/gitgen"
)

// recordDay writes a file and records the day in dir the way a run does.
func recordDay(t *testing.T, dir, day string, keep int) error {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "a.sql"), []byte("gen "+day+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := gitOptions(Options{OutDir: dir, DBs: []string{"d"}, Git: &gitgen.Options{Push: true, Remote: "origin", KeepDaily: keep}},
		fixedNow(day+"T03:00:00Z")())
	return recordGeneration(context.Background(), g, map[string]bool{"a.sql": true})
}

// A branch removed by --keep-daily is removed from the remote too, after the new
// generation was sent. When the push fails, the remote keeps the old generation,
// and the tool does not remember it: it stays until the user deletes it.
func TestRecordGenerationRemovesFromRemoteAfterPush(t *testing.T) {
	isolateGit(t)
	bare, dir := t.TempDir(), t.TempDir()
	runGit(t, bare, "init", "-q", "--bare")
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "remote", "add", "origin", bare)
	remote := func() string {
		return runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	}

	for _, day := range []string{"2026-11-27", "2026-11-28"} {
		if err := recordDay(t, dir, day, 2); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := remote(), "daily/2026-11-27\ndaily/2026-11-28"; got != want {
		t.Fatalf("remote = %q, want %q", got, want)
	}

	// The push fails: 11-27 is removed locally and stays on the remote.
	runGit(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))
	if err := recordDay(t, dir, "2026-11-29", 2); err == nil {
		t.Fatal("the push to a missing remote succeeded")
	}
	if got := remote(); !strings.Contains(got, "daily/2026-11-27") {
		t.Fatalf("the remote lost the old generation although the push failed: %q", got)
	}

	// Back on the remote: 11-29 is sent, then 11-28 (removed in this run) is deleted.
	// 11-27 was removed by the failed run, so it stays for the user to delete.
	runGit(t, dir, "remote", "set-url", "origin", bare)
	if err := recordDay(t, dir, "2026-11-30", 2); err != nil {
		t.Fatal(err)
	}
	if got, want := remote(), "daily/2026-11-27\ndaily/2026-11-29\ndaily/2026-11-30"; got != want {
		t.Fatalf("remote = %q, want %q", got, want)
	}
}
