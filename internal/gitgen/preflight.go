package gitgen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Preflight checks, before anything is read from the database, that the git
// step can finish. It touches nothing: the output directory is not created.
func Preflight(ctx context.Context, o Options) error {
	if err := checkBinary(ctx, o); err != nil {
		return err
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	anc := nearestExisting(dir)
	_, ownErr := os.Lstat(filepath.Join(dir, ".git"))
	own := ownErr == nil
	if own {
		top, err := o.repo(dir).git(ctx, "rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		// The same directory, not the same spelling: on a file system that ignores
		// case, or through a symlink, the two paths differ as strings.
		same, err := sameDir(top, dir)
		if err != nil {
			return err
		}
		if !same {
			return notOwnRepo(dir)
		}
		// A linked worktree keeps its git directory apart from the common one that
		// holds the configuration, objects and reflogs, which the repository it was
		// made from shares.
		if same, err = ownGitDir(ctx, o.repo(dir)); err != nil {
			return err
		} else if !same {
			return notOwnRepo(dir)
		}
	} else if _, err := o.repo(anc).git(ctx, "rev-parse", "--show-toplevel"); err == nil {
		// Something above the directory is a repository: moving its HEAD to a
		// generation branch would wreck it.
		return notOwnRepo(dir)
	}
	cfgDir := anc
	if own {
		cfgDir = dir
	}
	if err := checkIdentity(ctx, o.repo(cfgDir)); err != nil {
		return err
	}
	if own {
		if err := checkRepoState(ctx, o.repo(dir)); err != nil {
			return err
		}
	}
	if o.Push {
		remote := o.remote()
		if !own {
			return fmt.Errorf("--git-push needs the remote %q, but the repository does not exist yet; run git init and git remote add %s <url> in the output directory first", remote, remote)
		}
		if _, err := o.repo(dir).git(ctx, "remote", "get-url", remote); err != nil {
			return fmt.Errorf("--git-push: the remote %q is not set in the repository (git remote add %s <url>)", remote, remote)
		}
	}
	return nil
}

// checkBinary makes sure the git executable can be run and logs, once for a
// run, which one it is and its version.
func checkBinary(ctx context.Context, o Options) error {
	var path string
	var err error
	if o.Binary == "" {
		if path, err = exec.LookPath("git"); err != nil {
			return fmt.Errorf("--git-commit needs the git command in PATH, or --git-path: %w", err)
		}
	} else {
		// A relative path would name another file for git, which runs with -C.
		if !filepath.IsAbs(o.Binary) {
			return fmt.Errorf("--git-path must be an absolute path, not %q", o.Binary)
		}
		// LookPath of a path checks that it is a file that can be executed.
		if path, err = exec.LookPath(o.Binary); err != nil {
			return fmt.Errorf("--git-path: %w", err)
		}
	}
	// No directory: the output directory may not exist yet, and the current one
	// may be one that cannot be entered.
	out, err := o.repo("").git(ctx, "--version")
	if err != nil {
		return fmt.Errorf("cannot run %s: %w", path, err)
	}
	version, ok := strings.CutPrefix(out, "git version ")
	if !ok {
		return fmt.Errorf("%s is not git: --version does not print \"git version ...\"", path)
	}
	o.log().Info("git binary", "path", path, "version", version)
	return nil
}

// sameDir reports whether a and b are the same directory, as the file system
// sees it (os.SameFile), whatever their spelling.
func sameDir(a, b string) (bool, error) {
	sa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(sa, sb), nil
}

// ownGitDir reports whether the git directory of the repository of r is also
// its common directory, that is, nothing else shares it. A submodule passes: its
// git directory (.git/modules/NAME) is its own common directory too (R-269).
func ownGitDir(ctx context.Context, r repo) (bool, error) {
	gitDir, err := r.gitPath(ctx, "--git-dir")
	if err != nil {
		return false, err
	}
	common, err := r.gitPath(ctx, "--git-common-dir")
	if err != nil {
		return false, err
	}
	return sameDir(gitDir, common)
}

func notOwnRepo(dir string) error {
	return fmt.Errorf("the output directory must be the top of its own git repository, but %s is not (a generation moves HEAD and would break a repository that holds other work)", dir)
}

// nearestExisting returns the longest existing prefix of dir.
func nearestExisting(dir string) string {
	anc := dir
	for {
		if _, err := os.Lstat(anc); err == nil {
			return anc
		}
		parent := filepath.Dir(anc)
		if parent == anc {
			return anc
		}
		anc = parent
	}
}

// checkIdentity needs user.name and user.email (or the four environment
// variables): the tool does not set them, as it does not override any other
// setting of the user.
func checkIdentity(ctx context.Context, r repo) error {
	_, nameErr := r.git(ctx, "config", "--get", "user.name")
	_, mailErr := r.git(ctx, "config", "--get", "user.email")
	if nameErr == nil && mailErr == nil {
		return nil
	}
	env := true
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		if os.Getenv(k) == "" {
			env = false
		}
	}
	if env {
		return nil
	}
	return errors.New("git needs user.name and user.email to record a generation (git config user.name ...; the tool does not set them)")
}

// checkRepoState refuses a repository that is in the middle of another
// operation, and a branch name that would clash with the generation branches.
func checkRepoState(ctx context.Context, r repo) error {
	for _, name := range []string{"daily", "weekly"} {
		if _, err := r.git(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+name); err == nil {
			return fmt.Errorf("the branch %q exists, so git cannot create %s/...; rename it", name, name)
		}
	}
	for _, c := range []struct{ path, what string }{
		{"rebase-merge", "a rebase is in progress"},
		{"rebase-apply", "a rebase is in progress"},
		{"MERGE_HEAD", "a merge is in progress"},
		{"index.lock", "another git command holds index.lock"},
	} {
		p, err := r.gitPath(ctx, "--git-path", c.path)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s (%s exists)", c.what, p)
		}
	}
	return nil
}
