package gitgen

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
)

// planPrune returns the managed branches under kind ("daily" or "weekly") that
// fall outside the keep with the newest names, oldest first. flag names the
// option for the message. Branches are counted, not days or weeks: a day without
// a dump does not shorten what is kept. Branches that are not managed are not
// read. Nothing is deleted.
func planPrune(ctx context.Context, r repo, kind, flag string, keep int, current string) ([]string, error) {
	tips, err := branchTips(ctx, r, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/"+kind)
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(tips)) // zero-padded dates: the name order is the time order
	if len(names) <= keep {
		return nil, nil
	}
	removed := names[:len(names)-keep]
	// A branch dated after the current one (the clock went back) would push the
	// current one out of the kept ones: stop before anything is deleted.
	if slices.Contains(removed, current) {
		return nil, fmt.Errorf("%s %d would delete the current branch %s, because %d branches are dated after it; raise the number or remove them by hand", flag, keep, current, len(names)-slices.Index(names, current)-1)
	}
	return removed, nil
}

// removeBranches deletes the local branches named.
func removeBranches(ctx context.Context, r repo, names []string, log *slog.Logger) error {
	for _, name := range names {
		if _, err := r.git(ctx, "branch", "-D", name); err != nil {
			return err
		}
		log.Info("git branch removed", "branch", name)
	}
	return nil
}

// DeleteRemote deletes from the remote the generation branches named, which a
// run removed locally. It deletes only these names, and only those the remote
// has: a branch the remote has and the local repository lacks is not touched,
// so a new machine with an empty repository does not wipe the remote's
// generations. A name that is not a generation branch is an error. The remote
// tip is not compared with the deleted one: one machine writes to a remote
// (README, "Old generations"), so nobody else moves these branches.
func DeleteRemote(ctx context.Context, o Options, names []string) error {
	for _, name := range names {
		if !IsManagedBranch(name) {
			return fmt.Errorf("refusing to delete %q from the remote: not a generation branch", name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	r := o.repo(o.Dir)
	remote := o.remote()
	have, err := branchTips(ctx, r, "ls-remote", "--heads", remote, "refs/heads/daily/*", "refs/heads/weekly/*")
	if err != nil {
		return err
	}
	args := []string{"push", "-q", remote, "--delete"}
	var del []string
	for _, name := range names {
		if _, ok := have[name]; ok {
			del = append(del, name)
			args = append(args, "refs/heads/"+name)
		}
	}
	if len(del) == 0 {
		return nil
	}
	if _, err := r.git(ctx, args...); err != nil {
		return err
	}
	o.log().Info("git remote branches removed", "remote", remote, "branches", strings.Join(del, ","))
	return nil
}
