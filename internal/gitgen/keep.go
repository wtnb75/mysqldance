package gitgen

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
)

// pruneDaily deletes the managed daily branches except the keep with the newest
// names, and returns the deleted ones, oldest first. Branches are counted, not
// days: a day without a dump does not shorten what is kept. Branches that are
// not managed are not read.
func pruneDaily(ctx context.Context, r repo, keep int, today string, log *slog.Logger) ([]string, error) {
	tips, err := branchTips(ctx, r, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/daily")
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(tips)) // zero-padded dates: the name order is the time order
	if len(names) <= keep {
		return nil, nil
	}
	removed := names[:len(names)-keep]
	// A branch dated after today (the clock went back) would push today's out of
	// the kept ones: stop before anything is deleted.
	if slices.Contains(removed, today) {
		return nil, fmt.Errorf("--keep-daily %d would delete today's branch %s, because %d branches are dated after it; raise the number or remove them by hand", keep, today, len(names)-slices.Index(names, today)-1)
	}
	for _, name := range removed {
		if _, err := r.git(ctx, "branch", "-D", name); err != nil {
			return nil, err
		}
		log.Info("git branch removed", "branch", name)
	}
	return removed, nil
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
	r := repo{o.Dir}
	remote := o.remote()
	have, err := branchTips(ctx, r, "ls-remote", "--heads", remote, "refs/heads/daily/*")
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
