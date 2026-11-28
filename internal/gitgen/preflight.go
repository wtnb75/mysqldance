package gitgen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Preflight checks, before anything is read from the database, that the git
// step can finish. It touches nothing: the output directory is not created.
func Preflight(ctx context.Context, o Options) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("--git-commit needs the git command in PATH: %w", err)
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	anc, rest := nearestExisting(dir)
	realAnc, err := filepath.EvalSymlinks(anc)
	if err != nil {
		return err
	}
	_, ownErr := os.Lstat(filepath.Join(dir, ".git"))
	own := ownErr == nil
	if own {
		realDir := filepath.Join(realAnc, rest)
		top, err := repo{dir}.git(ctx, "rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		realTop, err := filepath.EvalSymlinks(top)
		if err != nil {
			return err
		}
		if realTop != realDir {
			return notOwnRepo(dir)
		}
	} else if _, err := (repo{anc}).git(ctx, "rev-parse", "--show-toplevel"); err == nil {
		// Something above the directory is a repository: moving its HEAD to a
		// generation branch would wreck it.
		return notOwnRepo(dir)
	}
	cfgDir := anc
	if own {
		cfgDir = dir
	}
	if err := checkIdentity(ctx, cfgDir); err != nil {
		return err
	}
	if own {
		if err := checkRepoState(ctx, dir); err != nil {
			return err
		}
	}
	if o.Push {
		remote := o.remote()
		if !own {
			return fmt.Errorf("--git-push needs the remote %q, but the repository does not exist yet; run git init and git remote add %s <url> in the output directory first", remote, remote)
		}
		if _, err := (repo{dir}).git(ctx, "remote", "get-url", remote); err != nil {
			return fmt.Errorf("--git-push: the remote %q is not set in the repository (git remote add %s <url>)", remote, remote)
		}
	}
	return nil
}

func notOwnRepo(dir string) error {
	return fmt.Errorf("the output directory must be the top of its own git repository, but %s is not (a generation moves HEAD and would break a repository that holds other work)", dir)
}

// nearestExisting returns the longest existing prefix of dir and the rest.
func nearestExisting(dir string) (anc, rest string) {
	anc = dir
	for {
		if _, err := os.Lstat(anc); err == nil {
			rest, _ = filepath.Rel(anc, dir)
			if rest == "." {
				rest = ""
			}
			return anc, rest
		}
		parent := filepath.Dir(anc)
		if parent == anc {
			return anc, ""
		}
		anc = parent
	}
}

// checkIdentity needs user.name and user.email (or the four environment
// variables): the tool does not set them, as it does not override any other
// setting of the user.
func checkIdentity(ctx context.Context, dir string) error {
	r := repo{dir}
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
func checkRepoState(ctx context.Context, dir string) error {
	r := repo{dir}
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
		p, err := r.git(ctx, "rev-parse", "--git-path", c.path)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s (%s exists)", c.what, p)
		}
	}
	return nil
}
