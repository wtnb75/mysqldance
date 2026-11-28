package gitgen

import (
	"context"
	"reflect"
	"testing"
)

// withRemote makes dir a repository with a bare repository as origin and
// returns the bare one.
func withRemote(t *testing.T, dir string) string {
	t.Helper()
	bare := t.TempDir()
	runGit(t, bare, "init", "-q", "--bare")
	initRepo(t, dir)
	runGit(t, dir, "remote", "add", "origin", bare)
	return bare
}

func push(t *testing.T, o Options) []string {
	t.Helper()
	o.Push = true
	got, err := Push(context.Background(), o)
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	return got
}

func TestPushNewGeneration(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	res := commit(t, o, "a.sql")
	got := push(t, o)
	if want := []string{"daily/2026-11-28"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed %v, want %v", got, want)
	}
	if remote := runGit(t, bare, "rev-parse", "daily/2026-11-28"); remote != res.Commit {
		t.Fatalf("remote tip %s, local %s", remote, res.Commit)
	}
}

func TestPushIsIdempotent(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	withRemote(t, dir)
	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	commit(t, o, "a.sql")
	push(t, o)
	if got := push(t, o); len(got) != 0 {
		t.Fatalf("second push sent %v", got)
	}
}

func TestPushSendsMissingOlderGenerations(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	for i, day := range []string{"2026-11-27", "2026-11-28", "2026-11-29"} {
		writeFile(t, dir, "a.sql", string(rune('a'+i))+"\n")
		commit(t, opts(dir, day+"T03:00:00Z"), "a.sql")
	}
	got := push(t, opts(dir, "2026-11-29T03:00:00Z"))
	if want := []string{"daily/2026-11-27", "daily/2026-11-28", "daily/2026-11-29"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed %v, want %v", got, want)
	}
	if out := runGit(t, bare, "branch", "--list", "daily/*"); out == "" {
		t.Fatal("the remote has no generation")
	}
}

func TestPushSameDayFastForward(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	push(t, opts(dir, "2026-11-28T03:00:00Z"))
	writeFile(t, dir, "a.sql", "y\n")
	res := commit(t, opts(dir, "2026-11-28T15:00:00Z"), "a.sql")
	push(t, opts(dir, "2026-11-28T15:00:00Z"))
	if remote := runGit(t, bare, "rev-parse", "daily/2026-11-28"); remote != res.Commit {
		t.Fatalf("remote tip %s, want %s", remote, res.Commit)
	}
}

func TestPushIgnoresUserBranches(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "mine")
	runGit(t, dir, "branch", "feature/x")
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	push(t, opts(dir, "2026-11-28T03:00:00Z"))
	if out := runGit(t, bare, "for-each-ref", "--format=%(refname)"); out != "refs/heads/daily/2026-11-28" {
		t.Fatalf("remote refs = %q", out)
	}
}

func TestPushFailureKeepsLocal(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	runGit(t, dir, "remote", "add", "origin", t.TempDir()+"/does-not-exist")
	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	res := commit(t, o, "a.sql")
	o.Push = true
	if _, err := Push(context.Background(), o); err == nil {
		t.Fatal("Push to a missing remote succeeded")
	}
	if got := runGit(t, dir, "rev-parse", "daily/2026-11-28"); got != res.Commit {
		t.Fatalf("local tip changed: %s", got)
	}
}

func TestPushNeverForces(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	other := t.TempDir()
	initRepo(t, other)
	runGit(t, other, "commit", "-q", "--allow-empty", "-m", "someone else")
	runGit(t, other, "push", "-q", bare, "HEAD:refs/heads/daily/2026-11-28")
	theirs := runGit(t, bare, "rev-parse", "daily/2026-11-28")

	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	commit(t, o, "a.sql")
	o.Push = true
	if _, err := Push(context.Background(), o); err == nil {
		t.Fatal("Push over an unrelated branch succeeded")
	}
	if got := runGit(t, bare, "rev-parse", "daily/2026-11-28"); got != theirs {
		t.Fatalf("remote branch was overwritten: %s", got)
	}
}
