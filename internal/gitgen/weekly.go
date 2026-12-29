package gitgen

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// writeWeekly points the branch of the ISO week at one commit on the root that
// has the tree, the message, the author and the dates of the daily commit tip, and
// returns the branch. Everything in the commit comes from tip, so the same tip
// gives the same commit, and a run that changes nothing moves nothing. The branch
// is cut again from the root on each run and so is not a descendant of what it
// pointed at before: it is sent with force (Push). No file is staged and the
// working tree is not read.
func writeWeekly(ctx context.Context, r repo, root, tip, branch string, log *slog.Logger) (string, error) {
	// The fields hold no NUL byte; the message is last, so it may hold anything.
	// A user's log.showSignature would print verification lines ahead of them
	// (and a failed check is an error), so it is turned off here; -c is used
	// because git 2.7.4 has no --no-show-signature.
	out, err := r.run(ctx, nil, "", "-c", "log.showSignature=false", "log", "-1", "--date=raw", "--format=%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd%x00%T%x00%B", tip)
	if err != nil {
		return "", err
	}
	f := strings.SplitN(out, "\x00", 8)
	if len(f) != 8 {
		return "", fmt.Errorf("cannot read the commit %s for %s", tip, branch)
	}
	env := []string{
		"GIT_AUTHOR_NAME=" + f[0], "GIT_AUTHOR_EMAIL=" + f[1], "GIT_AUTHOR_DATE=" + f[2],
		"GIT_COMMITTER_NAME=" + f[3], "GIT_COMMITTER_EMAIL=" + f[4], "GIT_COMMITTER_DATE=" + f[5],
	}
	// log ends %B with a newline of its own, after the one the message has. The
	// message goes in through stdin; it is the tip's message with its trailing
	// newlines normalized to one.
	msg := strings.TrimRight(f[7], "\n") + "\n"
	c, err := r.run(ctx, env, msg, "commit-tree", f[6], "-p", root)
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(c)
	ref := "refs/heads/" + branch
	if old, err := r.git(ctx, "rev-parse", "--verify", "--quiet", ref); err != nil || old != commit {
		if _, err := r.git(ctx, "update-ref", ref, commit); err != nil {
			return "", err
		}
		log.Info("git weekly generation recorded", "branch", branch, "commit", commit)
	}
	return branch, nil
}
