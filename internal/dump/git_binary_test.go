package dump

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mysqldance/internal/gitgen"
)

// A git that cannot be run is refused before the database is reached and before
// the output directory is touched. No server is needed: the run must not get as
// far as connecting.
func TestRunBadGitBinaryLeavesOutputUntouched(t *testing.T) {
	tmp := t.TempDir()
	plain := filepath.Join(tmp, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, bin := range map[string]string{
		"relative":       "bin/git",
		"missing":        filepath.Join(tmp, "none"),
		"not executable": plain,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			kept := filepath.Join(dir, "d.00-schema.sql")
			if err := os.WriteFile(kept, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, out := range []string{dir, filepath.Join(dir, "new")} {
				err := Run(context.Background(), Options{DBs: []string{"d"}, OutDir: out, Git: &gitgen.Options{Binary: bin}})
				if !errors.Is(err, ErrGitPreflight) {
					t.Fatalf("err = %v, want ErrGitPreflight", err)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(kept); err != nil || string(b) != "old" || len(entries) != 1 {
				t.Fatalf("the output directory changed: %v, %q, %v", entries, b, err)
			}
		})
	}
}
