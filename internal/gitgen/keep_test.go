package gitgen

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// recordDays commits one generation for each day, each with its own content, and
// returns the options of the last one.
func recordDays(t *testing.T, dir string, keep int, days ...string) Options {
	t.Helper()
	var o Options
	for i, day := range days {
		writeFile(t, dir, "a.sql", "gen "+day+" "+strings.Repeat("x", i+1)+"\n")
		o = opts(dir, day+"T03:00:00Z")
		o.KeepDaily = keep
		commit(t, o, "a.sql")
	}
	return o
}

func branches(t *testing.T, dir string) string {
	t.Helper()
	return runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads")
}

func TestKeepDailyRemovesOldestManagedBranches(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "mine")
	runGit(t, dir, "branch", "feature/x")
	runGit(t, dir, "tag", "v1")
	mine := runGit(t, dir, "rev-parse", "feature/x")
	recordDays(t, dir, 2, "2026-11-26", "2026-11-27", "2026-11-28", "2026-11-29")

	got := branches(t, dir)
	for _, want := range []string{"daily/2026-11-28", "daily/2026-11-29", "feature/x"} {
		if !strings.Contains(got, want) {
			t.Errorf("branch %s is gone: %q", want, got)
		}
	}
	for _, gone := range []string{"daily/2026-11-26", "daily/2026-11-27"} {
		if strings.Contains(got, gone) {
			t.Errorf("branch %s was not removed: %q", gone, got)
		}
	}
	if runGit(t, dir, "rev-parse", "feature/x") != mine || runGit(t, dir, "tag", "--list", "v1") != "v1" {
		t.Error("a user's branch or tag was touched")
	}
}

func TestKeepDailyReturnsRemovedBranches(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	o := recordDays(t, dir, 0, "2026-11-26", "2026-11-27")
	writeFile(t, dir, "a.sql", "new\n")
	o.Now, o.KeepDaily = at("2026-11-28T03:00:00Z"), 1
	res := commit(t, o, "a.sql")
	if want := []string{"daily/2026-11-26", "daily/2026-11-27"}; !reflect.DeepEqual(res.Removed, want) {
		t.Fatalf("Removed = %v, want %v", res.Removed, want)
	}
}

func TestKeepDailyZeroKeepsEverything(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordDays(t, dir, 0, "2026-11-26", "2026-11-27", "2026-11-28")
	if n := len(strings.Fields(branches(t, dir))); n != 3 {
		t.Fatalf("%d branches, want 3", n)
	}
}

func TestKeepDailyCountsBranchesNotDays(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	// Days with no dump between them do not lower the number kept.
	recordDays(t, dir, 2, "2026-10-01", "2026-11-01", "2026-11-29")
	got := branches(t, dir)
	if want := "daily/2026-11-01\ndaily/2026-11-29"; got != want {
		t.Fatalf("branches = %q, want %q", got, want)
	}
}

func TestKeepDailyCountsTodayAmongTheKept(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordDays(t, dir, 1, "2026-11-27", "2026-11-28")
	if got := branches(t, dir); got != "daily/2026-11-28" {
		t.Fatalf("branches = %q", got)
	}
	// A second run on the same day removes nothing more.
	o := opts(dir, "2026-11-28T15:00:00Z")
	o.KeepDaily = 1
	if res := commit(t, o, "a.sql"); len(res.Removed) != 0 {
		t.Fatalf("Removed = %v", res.Removed)
	}
}

// A branch dated after today (the clock went back) would push today's branch out
// of the kept ones. The run stops before it deletes anything.
func TestKeepDailyRefusesToRemoveTodaysBranch(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordDays(t, dir, 0, "2026-11-20", "2026-11-30", "2026-12-01")
	o := opts(dir, "2026-11-29T03:00:00Z")
	o.KeepDaily = 1
	writeFile(t, dir, "a.sql", "today\n")
	if _, err := Commit(context.Background(), o, []string{"a.sql"}); err == nil {
		t.Fatal("Commit accepted a state where today's branch is not kept")
	}
	want := "daily/2026-11-20\ndaily/2026-11-29\ndaily/2026-11-30\ndaily/2026-12-01"
	if got := branches(t, dir); got != want {
		t.Fatalf("branches = %q, want %q (nothing deleted)", got, want)
	}
}

func TestKeepDailyLeavesNoBlobOfARemovedGeneration(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "only in the oldest\n")
	o := opts(dir, "2026-11-27T03:00:00Z")
	o.KeepDaily = 1
	commit(t, o, "a.sql")
	blob := runGit(t, dir, "rev-parse", "daily/2026-11-27:a.sql")
	writeFile(t, dir, "a.sql", "newer\n")
	o = opts(dir, "2026-11-28T03:00:00Z")
	o.KeepDaily = 1
	commit(t, o, "a.sql")
	if out := runGit(t, dir, "cat-file", "--batch-check=%(objectname)", "--batch-all-objects"); strings.Contains(out, blob) {
		t.Fatalf("the blob of the removed generation survived gc")
	}
}

func TestDeleteRemoteDeletesOnlyTheNamedBranchesThatExist(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	recordDays(t, dir, 0, "2026-11-26", "2026-11-27", "2026-11-28")
	push(t, opts(dir, "2026-11-28T03:00:00Z"))
	// A branch on the remote that is not local, and was not removed by this run.
	runGit(t, dir, "push", "-q", "origin", "daily/2026-11-28:refs/heads/daily/2026-01-01")

	o := opts(dir, "2026-11-28T03:00:00Z")
	// daily/2026-11-20 is not on the remote: deleting it must not fail the call.
	err := DeleteRemote(context.Background(), o, []string{"daily/2026-11-26", "daily/2026-11-20"})
	if err != nil {
		t.Fatalf("DeleteRemote: %v", err)
	}
	got := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if want := "daily/2026-01-01\ndaily/2026-11-27\ndaily/2026-11-28"; got != want {
		t.Fatalf("remote branches = %q, want %q", got, want)
	}
}

func TestDeleteRemoteRefusesAnUnmanagedName(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "mine")
	runGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/feature/x")
	if err := DeleteRemote(context.Background(), opts(dir, "2026-11-28T03:00:00Z"), []string{"feature/x"}); err == nil {
		t.Fatal("DeleteRemote accepted a name that is not a generation branch")
	}
	if out := runGit(t, bare, "for-each-ref", "--format=%(refname:short)"); out != "feature/x" {
		t.Fatalf("remote refs = %q", out)
	}
}
