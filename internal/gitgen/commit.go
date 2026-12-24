package gitgen

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EmptyTree is the hash of git's empty tree in a SHA-1 repository.
const EmptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// RootCommit is the hash of the fixed commit every generation branch starts
// from in a SHA-1 repository: the empty tree, no parent, and a fixed author and
// date, so it is the same in every repository of the same object format.
const RootCommit = "c684cbfa6f56efe977b595a49607810dfca4bf9c"

// EmptyTreeSHA256 and RootCommitSHA256 are the same two objects in a SHA-256
// repository.
const (
	EmptyTreeSHA256  = "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"
	RootCommitSHA256 = "3a492f521bee4b3aa512593bc579ca207d5449a59fbb509257891aeb810dd744"
)

// The identity and date of the root commit. They are part of its hash, so they
// never change.
const (
	rootName  = "mysqldance"
	rootEmail = "mysqldance@localhost"
	rootDate  = "@0 +0000"
)

// Result describes the generation Commit recorded.
type Result struct {
	Branch    string   // the generation branch, e.g. "daily/2026-11-28"
	Commit    string   // its tip after the call
	Tree      string   // the tree of the output directory
	Created   bool     // this call created the branch
	Unchanged bool     // the branch existed and its tip already has this tree
	Weekly    string   // the weekly branch of the day's ISO week, e.g. "weekly/2026-W48"; empty without KeepWeekly
	Removed   []string // the branches this call deleted because of KeepDaily and KeepWeekly: the daily ones, then the weekly ones, each oldest first
}

// Commit records the output directory as the generation of the day o.Now falls
// on (UTC). written holds the base names of the files this run wrote: each must
// end up in the tree, so a file hidden by an ignore rule is an error and not a
// silent gap in the backup. The user's own branches and tags are not touched.
func Commit(ctx context.Context, o Options, written []string) (Result, error) {
	log := o.log()
	r := o.repo(o.Dir)
	if err := setUpRepo(ctx, r, o.Dir, o.DirMode); err != nil {
		return Result{}, err
	}
	root, err := ensureRoot(ctx, r)
	if err != nil {
		return Result{}, err
	}
	now := o.now()
	branch := DailyBranch(now)
	ref := "refs/heads/" + branch
	parent := root
	tip, tipErr := r.git(ctx, "rev-parse", "--verify", "--quiet", ref)
	res := Result{Branch: branch, Created: tipErr != nil}
	if tipErr == nil {
		parent = tip
	}

	if _, err := r.git(ctx, "add", "-A"); err != nil {
		return Result{}, err
	}
	if err := checkStaged(ctx, r, written); err != nil {
		return Result{}, err
	}
	tree, err := r.git(ctx, "write-tree")
	if err != nil {
		return Result{}, err
	}
	res.Tree = tree
	if tipErr == nil {
		if tipTree, err := r.git(ctx, "rev-parse", tip+"^{tree}"); err != nil {
			return Result{}, err
		} else if tipTree == tree {
			res.Unchanged, res.Commit = true, tip
		}
	}
	if !res.Unchanged {
		msg := o.Message
		if msg == "" {
			msg = "mysqldance: dump"
		}
		date := fmt.Sprintf("@%d +0000", now.Unix())
		c, err := r.run(ctx, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, "",
			"commit-tree", tree, "-p", parent, "-m", msg)
		if err != nil {
			return Result{}, err
		}
		res.Commit = strings.TrimSpace(c)
		if _, err := r.git(ctx, "update-ref", ref, res.Commit); err != nil {
			return Result{}, err
		}
	}
	if _, err := r.git(ctx, "symbolic-ref", "HEAD", ref); err != nil {
		return Result{}, err
	}
	if res.Unchanged {
		log.Info("git generation unchanged", "branch", branch)
	} else {
		log.Info("git generation committed", "branch", branch, "commit", res.Commit, "tree", res.Tree)
	}

	// The order of the design (7.2, steps 4 to 6): the weekly branch is made before
	// the checks of the deletions, which can refuse a run (review R-263).
	if o.KeepWeekly > 0 {
		if res.Weekly, err = writeWeekly(ctx, r, root, res.Commit, WeeklyBranch(now), log); err != nil {
			return Result{}, err
		}
	}

	// Both lists are made before any branch is deleted, so a refusal of one leaves
	// the other kind whole too.
	var removed []string
	if o.KeepDaily > 0 {
		if removed, err = planPrune(ctx, r, "daily", "--keep-daily", o.KeepDaily, branch); err != nil {
			return Result{}, err
		}
	}
	if o.KeepWeekly > 0 {
		weekly, err := planPrune(ctx, r, "weekly", "--keep-weekly", o.KeepWeekly, res.Weekly)
		if err != nil {
			return Result{}, err
		}
		removed = append(removed, weekly...)
	}
	if err := removeBranches(ctx, r, removed, log); err != nil {
		return Result{}, err
	}
	res.Removed = removed

	start := time.Now()
	if _, err := r.git(ctx, "reflog", "expire", "--expire=now", "--all"); err != nil {
		return Result{}, err
	}
	gc := []string{"gc", "-q"}
	if !o.NoGCAggressive {
		gc = append(gc, "--aggressive")
	}
	if _, err := r.git(ctx, append(gc, "--prune=now")...); err != nil {
		return Result{}, err
	}
	log.Info("git gc done", "duration", time.Since(start))
	return res, nil
}

// setUpRepo makes dir a repository when it is not one, and keeps the settings
// that make a generation depend on the bytes of the files alone out of the
// working tree, so they are not part of any generation and do not reach a
// restore.
func setUpRepo(ctx context.Context, r repo, dir string, dirMode os.FileMode) error {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		if _, err := r.git(ctx, "init", "-q"); err != nil {
			return err
		}
	}
	// Before git writes any object, so nothing is ever readable by more than the
	// files are. .git is a file, not a directory, in a repository made with
	// --separate-git-dir, so the directory is asked of git. (The preflight has
	// refused a linked worktree, whose git directory is shared.)
	if dirMode != 0 {
		gitDir, err := r.gitPath(ctx, "--git-dir")
		if err != nil {
			return err
		}
		st, err := os.Stat(gitDir)
		if err != nil {
			return err
		}
		if cur := st.Mode().Perm(); cur&dirMode.Perm() != cur {
			if err := os.Chmod(gitDir, cur&dirMode.Perm()); err != nil {
				return err
			}
		}
	}
	if _, err := r.git(ctx, "config", "core.autocrlf", "false"); err != nil {
		return err
	}
	// git reads these two from the path --git-path gives, wherever the git
	// directory is.
	for _, f := range []struct{ name, line string }{
		{"info/exclude", ".mysqldance.lock"},
		{"info/attributes", "* -text"},
	} {
		p, err := r.gitPath(ctx, "--git-path", f.name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := ensureLine(p, f.line); err != nil {
			return err
		}
	}
	return nil
}

// ensureLine appends line to the file unless it already has it.
func ensureLine(path, line string) error {
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for l := range strings.SplitSeq(string(b), "\n") {
		if l == line {
			return nil
		}
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		b = append(b, '\n')
	}
	return os.WriteFile(path, append(b, line+"\n"...), 0o644)
}

// rootObjects returns the empty tree and the fixed root commit of the object
// format of the repository. Only the answer "sha256" means SHA-256: a git older
// than 2.29 prints an option it does not know as it is, and has SHA-1 only.
func rootObjects(ctx context.Context, r repo) (tree, root string, err error) {
	format, err := r.git(ctx, "rev-parse", "--show-object-format")
	if err != nil {
		return "", "", err
	}
	if format == "sha256" {
		return EmptyTreeSHA256, RootCommitSHA256, nil
	}
	return EmptyTree, RootCommit, nil
}

// ensureRoot makes sure the fixed root commit exists in the repository and
// returns its hash. It refuses a result that is not the fixed one of the object
// format: a root that differs between repositories would defeat the shared base
// of the branches.
func ensureRoot(ctx context.Context, r repo) (string, error) {
	tree, fixed, err := rootObjects(ctx, r)
	if err != nil {
		return "", err
	}
	if _, err := r.run(ctx, nil, "", "hash-object", "-t", "tree", "-w", "--stdin"); err != nil {
		return "", err
	}
	env := []string{
		"GIT_AUTHOR_NAME=" + rootName, "GIT_AUTHOR_EMAIL=" + rootEmail, "GIT_AUTHOR_DATE=" + rootDate,
		"GIT_COMMITTER_NAME=" + rootName, "GIT_COMMITTER_EMAIL=" + rootEmail, "GIT_COMMITTER_DATE=" + rootDate,
	}
	// A user's i18n.commitEncoding other than UTF-8 adds an "encoding" header to
	// the commit, which changes its hash; the setting is overridden for this one
	// command and nothing is written to the configuration.
	out, err := r.run(ctx, env, "", "-c", "i18n.commitEncoding=UTF-8", "commit-tree", tree, "-m", "root")
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(out)
	if root != fixed {
		return "", fmt.Errorf("the root commit is %s, not the fixed %s: this git writes commits differently", root, fixed)
	}
	return root, nil
}

// checkStaged fails when a file the run wrote is not in the index, which
// happens when an ignore rule (.gitignore, core.excludesFile) hides it.
func checkStaged(ctx context.Context, r repo, written []string) error {
	out, err := r.run(ctx, nil, "", "ls-files", "-z")
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for f := range strings.SplitSeq(out, "\x00") {
		have[f] = true
	}
	for _, f := range written {
		if !have[f] {
			return fmt.Errorf("%s was written but git does not stage it; an ignore rule (.gitignore or core.excludesFile) hides it, and it would be missing from the generation", f)
		}
	}
	return nil
}
