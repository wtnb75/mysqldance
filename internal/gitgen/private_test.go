package gitgen

import (
	"os"
	"path/filepath"
	"testing"
)

// With Private set the repository is closed to group and others, so a dump made
// with --file-mode 0400 does not become readable through the copies in .git.
func TestCommitPrivateRepoIsOwnerOnly(t *testing.T) {
	isolateGit(t)
	for _, day := range []string{"2026-11-28T03:00:00Z", "2026-11-29T03:00:00Z"} { // new repository, then an existing one
		dir := t.TempDir()
		writeFile(t, dir, "a.sql", "x\n")
		o := opts(dir, day)
		o.Private = true
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			t.Fatal("the repository exists before the first run")
		}
		commit(t, o, "a.sql")
		writeFile(t, dir, "a.sql", "y\n")
		commit(t, o, "a.sql")
		st, err := os.Stat(filepath.Join(dir, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o700 {
			t.Fatalf(".git mode = %o, want 700", st.Mode().Perm())
		}
	}
}

func TestCommitNotPrivateLeavesGitModeAlone(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	st, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o700 != 0o700 {
		t.Fatalf(".git mode = %o", st.Mode().Perm())
	}
}
