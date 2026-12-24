package gitgen

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A repository whose .git is a file (git init --separate-git-dir, a submodule
// or a worktree) is recorded like any other: the settings go to the real git
// directory, which is found with git and not by joining ".git".
func TestCommitSeparateGitDir(t *testing.T) {
	isolateGit(t)
	dir, gitDir := t.TempDir(), filepath.Join(t.TempDir(), "real.git")
	runGit(t, dir, "init", "-q", "--separate-git-dir", gitDir)
	if st, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || st.IsDir() {
		t.Fatalf(".git should be a file here: %v", err)
	}
	writeFile(t, dir, "a.sql", "x\n")
	if err := preflight(dir, false); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	o := opts(dir, "2026-11-28T03:00:00Z")
	o.DirMode = 0o700
	res := commit(t, o, "a.sql")
	if got := runGit(t, dir, "rev-parse", res.Branch+"^"); got != RootCommit {
		t.Fatalf("root = %s", got)
	}
	for _, f := range []string{"exclude", "attributes"} {
		if _, err := os.Stat(filepath.Join(gitDir, "info", f)); err != nil {
			t.Fatalf("info/%s is not in the real git directory: %v", f, err)
		}
	}
	if st, err := os.Stat(gitDir); err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the real git directory was not limited by DirMode: %v %v", st, err)
	}
	if got := runGit(t, dir, "config", "core.autocrlf"); got != "false" {
		t.Fatalf("core.autocrlf = %q", got)
	}
}

// A linked worktree shares its configuration, info files, objects and reflogs
// with the repository it was made from, and the generation step writes to and
// prunes all of them: it would change a repository that holds other work. (A
// submodule keeps a git directory of its own, which is its common directory
// too, so it is not refused.)
func TestPreflightLinkedWorktree(t *testing.T) {
	isolateGit(t)
	main := t.TempDir()
	initRepo(t, main)
	runGit(t, main, "commit", "-q", "--allow-empty", "-m", "x")
	dir := filepath.Join(t.TempDir(), "wt")
	runGit(t, main, "worktree", "add", "-q", "--detach", dir)
	wantErr(t, preflight(dir, false), "own git repository")
}

// A user's i18n.commitEncoding adds an encoding header to a commit, which would
// change the hash of the root commit.
func TestCommitRootIgnoresCommitEncoding(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	runGit(t, dir, "config", "i18n.commitEncoding", "ISO-8859-1")
	writeFile(t, dir, "a.sql", "x\n")
	res := commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	if got := runGit(t, dir, "rev-parse", res.Branch+"^"); got != RootCommit {
		t.Fatalf("root = %s, want RootCommit %s", got, RootCommit)
	}
}

func TestSameDir(t *testing.T) {
	a := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(a, link); err != nil {
		t.Skip("symlinks are not available")
	}
	if same, err := sameDir(a, link); err != nil || !same {
		t.Fatalf("sameDir(dir, symlink) = %v, %v", same, err)
	}
	if same, err := sameDir(a, t.TempDir()); err != nil || same {
		t.Fatalf("sameDir(a, b) = %v, %v", same, err)
	}
}

// On a file system that ignores case, the top of the repository may be spelled
// differently from the output directory the user gave.
func TestPreflightOwnRepoOtherSpelling(t *testing.T) {
	isolateGit(t)
	dir := filepath.Join(t.TempDir(), "Out")
	initRepo(t, dir)
	alt := filepath.Join(filepath.Dir(dir), "out")
	if _, err := os.Stat(alt); err != nil {
		t.Skip("the file system is case sensitive")
	}
	if err := preflight(alt, false); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
}

// git must never wait for a credential on a terminal: an unattended run would
// hang. The variable is set on every call, which covers push and ls-remote.
func TestGitDisablesTerminalPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "env")
	script := "#!/bin/sh\necho \"$GIT_TERMINAL_PROMPT\" >> \"$GITGEN_OUT\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("GITGEN_OUT", out)
	t.Setenv("GIT_TERMINAL_PROMPT", "1") // the user's own setting does not win
	r := repo{dir: t.TempDir()}
	for _, args := range [][]string{{"push", "-q", "origin"}, {"ls-remote", "--heads", "origin"}} {
		if _, err := r.git(context.Background(), args...); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "0\n0\n" {
		t.Fatalf("GIT_TERMINAL_PROMPT seen by git = %q", got)
	}
}

// An interrupted run (Ctrl-C, SIGTERM; the command turns both into a cancel of
// the context) must not leave .git/index.lock behind, so the next run is not
// stopped by its preflight. This uses the real git: a clean filter holds
// "git add" while it has the index locked.
func TestCommitCancelLeavesNoIndexLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	isolateGit(t)
	dir, tmp := t.TempDir(), t.TempDir()
	ready, release := filepath.Join(tmp, "ready"), filepath.Join(tmp, "release")
	initRepo(t, dir)
	filter := "exec 2>/dev/null; touch " + ready + "; while [ ! -e " + release + " ]; do sleep 0.05; done; cat"
	// git runs the command with sh -c, so it needs no shell of its own; a nested
	// one would keep git's stderr pipe open after the interrupt.
	runGit(t, dir, "config", "filter.slow.clean", filter)
	writeFile(t, dir, ".gitattributes", "*.sql filter=slow\n")
	writeFile(t, dir, "a.sql", "x\n")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o644) }) // lets the filter that outlives git end

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Commit(ctx, opts(dir, "2026-11-28T03:00:00Z"), []string{"a.sql"})
		done <- err
	}()
	deadline := time.After(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("Commit ended before the filter ran: %v", err)
		case <-deadline:
			t.Fatal("git add did not reach the filter")
		case <-time.After(10 * time.Millisecond):
		}
	}
	lock := filepath.Join(dir, ".git", "index.lock")
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("git add should hold index.lock while the filter runs: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a canceled Commit reported success")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Commit was not stopped by the cancel")
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatalf("index.lock was left behind (stat err %v)", err)
	}

	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := preflight(dir, false); err != nil {
		t.Fatalf("Preflight after the interrupt: %v", err)
	}
	res, err := Commit(context.Background(), opts(dir, "2026-11-28T03:00:00Z"), []string{"a.sql"})
	if err != nil {
		t.Fatalf("the next run failed: %v", err)
	}
	if !strings.HasPrefix(res.Branch, "daily/") || res.Commit == "" {
		t.Fatalf("result = %+v", res)
	}
}
