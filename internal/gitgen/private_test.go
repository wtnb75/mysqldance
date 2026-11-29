package gitgen

import (
	"os"
	"path/filepath"
	"testing"
)

func gitMode(t *testing.T, dir string) os.FileMode {
	t.Helper()
	st, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

// DirMode closes .git to what the files are closed to, so the copies git keeps
// of a dump made with --file-mode 0400 are no more readable than the files.
func TestCommitDirModeTightensGit(t *testing.T) {
	isolateGit(t)
	for _, tt := range []struct {
		name string
		mode os.FileMode
		want os.FileMode
	}{
		{"owner only", 0o700, 0o700},
		{"group may read", 0o750, 0o750},
		{"other may read", 0o705, 0o705},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "a.sql", "x\n")
			initRepo(t, dir)
			if err := os.Chmod(filepath.Join(dir, ".git"), 0o777); err != nil { // wider than any mode asked for
				t.Fatal(err)
			}
			o := opts(dir, "2026-11-28T03:00:00Z")
			o.DirMode = tt.mode
			commit(t, o, "a.sql")
			writeFile(t, dir, "a.sql", "y\n")
			commit(t, o, "a.sql")
			if got := gitMode(t, dir); got != tt.want {
				t.Fatalf(".git mode = %o, want %o", got, tt.want)
			}
		})
	}
}

// A new repository is closed before git writes its first object.
func TestCommitDirModeOnNewRepo(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	o.DirMode = 0o700
	commit(t, o, "a.sql")
	if got := gitMode(t, dir); got != 0o700 {
		t.Fatalf(".git mode = %o, want 700", got)
	}
}

// DirMode only takes bits away: a stricter .git (a strict umask) is kept.
func TestCommitDirModeNeverWidens(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	initRepo(t, dir)
	if err := os.Chmod(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	o := opts(dir, "2026-11-28T03:00:00Z")
	o.DirMode = 0o755
	commit(t, o, "a.sql")
	if got := gitMode(t, dir); got != 0o700 {
		t.Fatalf(".git mode = %o, want it kept at 700", got)
	}
}

func TestCommitNoDirModeLeavesGitModeAlone(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	initRepo(t, dir)
	if err := os.Chmod(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	if got := gitMode(t, dir); got != 0o755 {
		t.Fatalf(".git mode = %o, want 755 untouched", got)
	}
}
