package gitgen

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func preflight(dir string, push bool) error {
	return Preflight(context.Background(), Options{Dir: dir, Push: push})
}

func wantErr(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want an error containing %q, got nil", sub)
	}
	if !strings.Contains(err.Error(), sub) {
		t.Fatalf("error %q does not contain %q", err, sub)
	}
}

func TestPreflightOK_NewDir(t *testing.T) {
	isolateGit(t)
	dir := filepath.Join(t.TempDir(), "out")
	if err := preflight(dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("Preflight created the output directory (stat err %v)", err)
	}
}

func TestPreflightOK_OwnRepo(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	if err := preflight(dir, false); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightNestedRepo(t *testing.T) {
	isolateGit(t)
	parent := t.TempDir()
	initRepo(t, parent)
	child := filepath.Join(parent, "out")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	wantErr(t, preflight(child, false), "own git repository")
}

func TestPreflightNestedRepo_MissingDir(t *testing.T) {
	isolateGit(t)
	parent := t.TempDir()
	initRepo(t, parent)
	wantErr(t, preflight(filepath.Join(parent, "a", "b"), false), "own git repository")
}

func TestPreflightSymlinkedDir(t *testing.T) {
	isolateGit(t)
	real := t.TempDir()
	initRepo(t, real)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks are not available")
	}
	if err := preflight(link, false); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightNoIdentity(t *testing.T) {
	isolateGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := t.TempDir()
	initRepo(t, dir)
	wantErr(t, preflight(dir, false), "user.name")
}

func TestPreflightNoIdentity_NewDir(t *testing.T) {
	isolateGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	wantErr(t, preflight(filepath.Join(t.TempDir(), "out"), false), "user.name")
}

func TestPreflightRefConflict(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	runGit(t, dir, "branch", "daily")
	wantErr(t, preflight(dir, false), "daily")
}

func TestPreflightRebaseInProgress(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	if err := os.Mkdir(filepath.Join(dir, ".git", "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantErr(t, preflight(dir, false), "rebase")
}

func TestPreflightIndexLock(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	writeFile(t, filepath.Join(dir, ".git"), "index.lock", "")
	wantErr(t, preflight(dir, false), "index.lock")
}

func TestPreflightRemoteMissing(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	wantErr(t, preflight(dir, true), "origin")
}

func TestPreflightRemoteMissing_NewDir(t *testing.T) {
	isolateGit(t)
	wantErr(t, preflight(filepath.Join(t.TempDir(), "out"), true), "origin")
}

func TestPreflightRemoteDefaultsToOrigin(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	runGit(t, dir, "remote", "add", "origin", t.TempDir())
	if err := Preflight(context.Background(), Options{Dir: dir, Push: true}); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightNamedRemote(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	runGit(t, dir, "remote", "add", "origin", t.TempDir())
	wantErr(t, Preflight(context.Background(), Options{Dir: dir, Push: true, Remote: "backup"}), "backup")
}

func TestPreflightPathWithSpacesAndDash(t *testing.T) {
	isolateGit(t)
	dir := filepath.Join(t.TempDir(), "-x y", "ünï")
	if err := preflight(dir, false); err != nil {
		t.Fatalf("missing dir: %v", err)
	}
	initRepo(t, dir)
	if err := preflight(dir, false); err != nil {
		t.Fatalf("existing repo: %v", err)
	}
}

func TestPreflightNoGit(t *testing.T) {
	isolateGit(t)
	t.Setenv("PATH", "")
	wantErr(t, preflight(t.TempDir(), false), "git")
}
