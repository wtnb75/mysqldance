package gitgen

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// recordWeekly commits one generation for each day, each with its own content,
// with the given retention, and returns the options and result of the last one.
func recordWeekly(t *testing.T, dir string, keepDaily, keepWeekly int, days ...string) (Options, Result) {
	t.Helper()
	var o Options
	var res Result
	for i, day := range days {
		writeFile(t, dir, "a.sql", "gen "+day+" "+strings.Repeat("x", i+1)+"\n")
		o = opts(dir, day+"T03:00:00Z")
		o.KeepDaily, o.KeepWeekly = keepDaily, keepWeekly
		res = commit(t, o, "a.sql")
	}
	return o, res
}

// rawMessage is the message of the commit ref points at, byte for byte (runGit
// trims the trailing newlines, which is what would hide a stray one).
func rawMessage(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "cat-file", "commit", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	_, msg, _ := strings.Cut(string(out), "\n\n")
	return msg
}

func TestIsManagedBranchWeekly(t *testing.T) {
	for name, want := range map[string]bool{
		"weekly/2026-W48":   true,
		"weekly/2026-W53":   true,
		"daily/2026-11-28":  true,
		"weekly/2026-48":    false,
		"weekly/2026-W4":    false,
		"weekly/2026-W48x":  false,
		"xweekly/2026-W48":  false,
		"weekly/2026-W48/a": false,
		"weekly":            false,
	} {
		if got := IsManagedBranch(name); got != want {
			t.Errorf("IsManagedBranch(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestWeeklyBranchName(t *testing.T) {
	for day, want := range map[string]string{
		"2026-11-28T03:00:00Z": "weekly/2026-W48",
		"2026-12-28T03:00:00Z": "weekly/2026-W53",
		"2027-01-03T23:59:59Z": "weekly/2026-W53",
		"2027-01-04T00:00:00Z": "weekly/2027-W01",
		"2025-12-29T03:00:00Z": "weekly/2026-W01",
		"2026-01-05T03:00:00Z": "weekly/2026-W02",
	} {
		if got := WeeklyBranch(at(day)()); got != want {
			t.Errorf("WeeklyBranch(%s) = %q, want %q", day, got, want)
		}
	}
}

// The weekly branch is one commit on the root with the tree, the message and the
// dates of the day's tip, so the same tree gives the same hash on every run.
func TestKeepWeeklyMirrorsTheDailyTip(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	_, res := recordWeekly(t, dir, 0, 4, "2026-11-28")
	if res.Weekly != "weekly/2026-W48" {
		t.Fatalf("Weekly = %q", res.Weekly)
	}
	if got, want := runGit(t, dir, "rev-parse", "weekly/2026-W48^{tree}"), runGit(t, dir, "rev-parse", "daily/2026-11-28^{tree}"); got != want {
		t.Fatalf("weekly tree %s, daily tree %s", got, want)
	}
	if got := runGit(t, dir, "rev-parse", "weekly/2026-W48^"); got != RootCommit {
		t.Fatalf("weekly parent = %s, want the root", got)
	}
	const format = "%an|%ae|%aI|%cn|%ce|%cI|%B"
	if got, want := runGit(t, dir, "log", "-1", "--format="+format, "weekly/2026-W48"), runGit(t, dir, "log", "-1", "--format="+format, "daily/2026-11-28"); got != want {
		t.Fatalf("weekly commit\n%s\ndaily commit\n%s", got, want)
	}
	if got, want := rawMessage(t, dir, "weekly/2026-W48"), rawMessage(t, dir, "daily/2026-11-28"); got != want {
		t.Fatalf("weekly message %q, daily message %q", got, want)
	}
	if got := runGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "daily/2026-11-28" {
		t.Fatalf("HEAD = %s, want the daily branch", got)
	}
}

// writeWeekly reads the tip with "git log", whose log.showSignature prints a
// verification status ahead of the commit fields (and fails when the check
// fails), so the command turns the setting off with -c: git 2.7.4 has no
// --no-show-signature (the git given here refuses it, as 2.7.4 does). A signed
// commit gives the same weekly commit either way.
func TestWriteWeeklyIgnoresLogShowSignature(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	isolateGit(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	initRepo(t, dir)
	// A fake gpg signs the tip and answers the check with a status line and a
	// human-readable line on stderr, which git prints to stdout ahead of the
	// commit fields.
	gpg := filepath.Join(t.TempDir(), "gpg")
	script := "#!/bin/sh\n" +
		"case \"$*\" in\n" +
		"  *--verify*)\n" +
		"    cat >/dev/null\n" +
		"    echo 'gpg: Good signature from \"Fake\"' >&2\n" +
		"    echo '[GNUPG:] GOODSIG fake Fake'\n" +
		"    exit 0;;\n" +
		"esac\n" +
		"cat >/dev/null\n" +
		"echo '[GNUPG:] SIG_CREATED D 1 8 00 0 0 0 0 fake' >&2\n" +
		"printf -- '-----BEGIN PGP SIGNATURE-----\\n\\nAAAA\\n-----END PGP SIGNATURE-----\\n'\n"
	if err := os.WriteFile(gpg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "config", "gpg.program", gpg)
	runGit(t, dir, "config", "user.signingkey", "fake")
	writeFile(t, dir, "a.sql", "one\n")
	runGit(t, dir, "add", "a.sql")
	runGit(t, dir, "commit", "-q", "-S", "-m", "signed generation")
	tip := runGit(t, dir, "rev-parse", "HEAD")
	if !strings.Contains(runGit(t, dir, "-c", "log.showSignature=false", "cat-file", "commit", tip), "gpgsig") {
		t.Fatal("test setup: the tip is not signed")
	}

	// The wrapper is a git that does not know --no-show-signature.
	old := filepath.Join(t.TempDir(), "git-old")
	wrapper := "#!/bin/sh\n" +
		"for a in \"$@\"; do\n" +
		"  if [ \"$a\" = \"--no-show-signature\" ]; then\n" +
		"    echo \"fatal: unrecognized argument: $a\" >&2\n" +
		"    exit 128\n" +
		"  fi\n" +
		"done\n" +
		"exec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(old, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	r := repo{dir: dir, bin: old}
	root, err := ensureRoot(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "config", "log.showSignature", "true")
	if _, err := writeWeekly(ctx, r, root, tip, "weekly/2026-W48", slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("writeWeekly with log.showSignature=true: %v", err)
	}
	const format = "%an|%ae|%ad|%cn|%ce|%cd|%T|%B"
	got, err := exec.Command("git", "-C", dir, "-c", "log.showSignature=false", "log", "-1", "--date=raw", "--format="+format, "weekly/2026-W48").Output()
	if err != nil {
		t.Fatal(err)
	}
	want, err := exec.Command("git", "-C", dir, "-c", "log.showSignature=false", "log", "-1", "--date=raw", "--format="+format, tip).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("weekly commit\n%s\ntip commit\n%s", got, want)
	}
	if got := runGit(t, dir, "rev-parse", "weekly/2026-W48^"); got != root {
		t.Fatalf("weekly parent = %s, want the root", got)
	}
}

// A run in the same week moves the weekly branch to the newest day: the last dump
// of the week is the one that stays. The branch keeps one commit on the root.
func TestKeepWeeklyCatchesUpWithinTheWeek(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordWeekly(t, dir, 0, 4, "2026-11-24", "2026-11-26", "2026-11-28")
	if got, want := runGit(t, dir, "rev-parse", "weekly/2026-W48^{tree}"), runGit(t, dir, "rev-parse", "daily/2026-11-28^{tree}"); got != want {
		t.Fatalf("weekly tree %s, newest daily tree %s", got, want)
	}
	if got := runGit(t, dir, "rev-list", "--count", "weekly/2026-W48"); got != "2" { // root + 1
		t.Fatalf("weekly has %s commits, want the root and one", got)
	}
	if got := runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/weekly"); got != "weekly/2026-W48" {
		t.Fatalf("weekly branches = %q", got)
	}
}

func TestKeepWeeklyIsStableOnARerun(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	o, _ := recordWeekly(t, dir, 0, 4, "2026-11-28")
	first := runGit(t, dir, "rev-parse", "weekly/2026-W48")
	o.Now = at("2026-11-28T15:00:00Z")
	commit(t, o, "a.sql") // same files: the day is unchanged
	if got := runGit(t, dir, "rev-parse", "weekly/2026-W48"); got != first {
		t.Fatalf("weekly moved on an unchanged rerun: %s -> %s", first, got)
	}
}

func TestKeepWeeklyAcrossTheISOYear(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordWeekly(t, dir, 0, 4, "2026-12-31", "2027-01-04")
	got := runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/weekly")
	if want := "weekly/2026-W53\nweekly/2027-W01"; got != want {
		t.Fatalf("weekly branches = %q, want %q", got, want)
	}
}

func TestKeepWeeklyRemovesTheOldestWeeks(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	_, res := recordWeekly(t, dir, 0, 2, "2026-11-10", "2026-11-17", "2026-11-24")
	got := runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/weekly")
	if want := "weekly/2026-W47\nweekly/2026-W48"; got != want {
		t.Fatalf("weekly branches = %q, want %q", got, want)
	}
	if want := []string{"weekly/2026-W46"}; !reflect.DeepEqual(res.Removed, want) {
		t.Fatalf("Removed = %v, want %v", res.Removed, want)
	}
	// KeepDaily was 0: the dailies are all there.
	if n := len(strings.Fields(runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/daily"))); n != 3 {
		t.Fatalf("%d daily branches, want 3", n)
	}
}

// Both retentions run in one call; Removed lists the dailies and then the weeklies.
func TestKeepDailyAndWeeklyTogether(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordWeekly(t, dir, 0, 0, "2026-11-10", "2026-11-17")
	o := opts(dir, "2026-11-24T03:00:00Z")
	o.KeepDaily, o.KeepWeekly = 1, 1
	writeFile(t, dir, "a.sql", "new\n")
	res := commit(t, o, "a.sql")
	if want := []string{"daily/2026-11-10", "daily/2026-11-17"}; !reflect.DeepEqual(res.Removed, want) {
		t.Fatalf("Removed = %v, want %v", res.Removed, want)
	}
	if got, want := branches(t, dir), "daily/2026-11-24\nweekly/2026-W48"; got != want {
		t.Fatalf("branches = %q, want %q", got, want)
	}
}

// Without --keep-weekly the weekly branches are neither made nor deleted, even
// those an earlier run made.
func TestKeepDailyAloneLeavesWeeklyBranches(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordWeekly(t, dir, 0, 5, "2026-11-10", "2026-11-17")
	before := runGit(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/weekly")
	_, res := recordWeekly(t, dir, 1, 0, "2026-11-24", "2026-12-01")
	if res.Weekly != "" {
		t.Fatalf("Weekly = %q without --keep-weekly", res.Weekly)
	}
	got := runGit(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/weekly")
	if got != before {
		t.Fatalf("weekly branches changed:\n%s\nwant\n%s", got, before)
	}
}

// A weekly branch dated after today (the clock went back) would push this week's
// out of the kept ones: stop before anything is deleted.
func TestKeepWeeklyRefusesToRemoveThisWeek(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	recordWeekly(t, dir, 0, 5, "2026-12-01", "2026-12-08")
	o := opts(dir, "2026-11-24T03:00:00Z")
	o.KeepWeekly = 1
	writeFile(t, dir, "a.sql", "today\n")
	if _, err := Commit(context.Background(), o, []string{"a.sql"}); err == nil {
		t.Fatal("Commit accepted a state where this week's branch is not kept")
	}
	got := runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/weekly")
	if want := "weekly/2026-W48\nweekly/2026-W49\nweekly/2026-W50"; got != want {
		t.Fatalf("weekly branches = %q, want %q (nothing deleted)", got, want)
	}
}

func TestKeepWeeklyLeavesNoBlobOfARemovedWeek(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "only in the oldest week\n")
	o := opts(dir, "2026-11-10T03:00:00Z")
	o.KeepDaily, o.KeepWeekly = 1, 1
	commit(t, o, "a.sql")
	blob := runGit(t, dir, "rev-parse", "weekly/2026-W46:a.sql")
	writeFile(t, dir, "a.sql", "newer\n")
	o = opts(dir, "2026-11-17T03:00:00Z")
	o.KeepDaily, o.KeepWeekly = 1, 1
	commit(t, o, "a.sql")
	if out := runGit(t, dir, "cat-file", "--batch-check=%(objectname)", "--batch-all-objects"); strings.Contains(out, blob) {
		t.Fatalf("the blob of the removed week survived gc")
	}
}

// The weekly branch is cut again as the week goes on, so it is sent with force;
// the daily branch is still never forced.
func TestPushSendsWeeklyWithForce(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	o, _ := recordWeekly(t, dir, 0, 4, "2026-11-24")
	if got, want := push(t, o), []string{"daily/2026-11-24", "weekly/2026-W48"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed %v, want %v", got, want)
	}
	sent := runGit(t, bare, "rev-parse", "weekly/2026-W48")
	o, _ = recordWeekly(t, dir, 0, 4, "2026-11-26")
	if got := runGit(t, dir, "rev-parse", "weekly/2026-W48"); got == sent {
		t.Fatal("test setup: the weekly tip did not move")
	}
	if got, want := push(t, o), []string{"daily/2026-11-26", "weekly/2026-W48"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed %v, want %v", got, want)
	}
	if got, want := runGit(t, bare, "rev-parse", "weekly/2026-W48"), runGit(t, dir, "rev-parse", "weekly/2026-W48"); got != want {
		t.Fatalf("remote weekly %s, local %s", got, want)
	}
	if got := push(t, o); len(got) != 0 {
		t.Fatalf("second push sent %v", got)
	}
}

func TestPushWeeklyDoesNotForceDaily(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	other := t.TempDir()
	initRepo(t, other)
	runGit(t, other, "commit", "-q", "--allow-empty", "-m", "someone else")
	runGit(t, other, "push", "-q", bare, "HEAD:refs/heads/daily/2026-11-24")
	theirs := runGit(t, bare, "rev-parse", "daily/2026-11-24")
	o, _ := recordWeekly(t, dir, 0, 4, "2026-11-24")
	o.Push = true
	if _, err := Push(context.Background(), o); err == nil {
		t.Fatal("Push over an unrelated daily branch succeeded")
	}
	if got := runGit(t, bare, "rev-parse", "daily/2026-11-24"); got != theirs {
		t.Fatalf("remote daily branch was overwritten: %s", got)
	}
}

// Without --keep-weekly a weekly branch in the repository is not sent.
func TestPushWithoutKeepWeeklySendsNoWeekly(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	recordWeekly(t, dir, 0, 4, "2026-11-24")
	o, _ := recordWeekly(t, dir, 0, 0, "2026-11-26")
	if got, want := push(t, o), []string{"daily/2026-11-24", "daily/2026-11-26"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed %v, want %v", got, want)
	}
	if got, want := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads"), "daily/2026-11-24\ndaily/2026-11-26"; got != want {
		t.Fatalf("remote refs = %q", got)
	}
}

func TestDeleteRemoteDeletesWeekly(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	o, _ := recordWeekly(t, dir, 0, 5, "2026-11-10", "2026-11-17")
	push(t, o)
	if err := DeleteRemote(context.Background(), o, []string{"weekly/2026-W46", "weekly/2026-W40"}); err != nil {
		t.Fatalf("DeleteRemote: %v", err)
	}
	got := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/weekly")
	if want := "weekly/2026-W47"; got != want {
		t.Fatalf("remote weekly branches = %q, want %q", got, want)
	}
}
