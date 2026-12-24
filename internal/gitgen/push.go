package gitgen

import (
	"context"
	"sort"
	"strings"
)

// Push sends the generation branches the remote lacks, or has at another
// commit, and returns their names in order. A daily branch is never forced: a
// remote one that is not an ancestor of the local one is an error, not an
// overwrite. A weekly branch is cut again from the root while its week goes on,
// so it is sent with force; it is sent only when o.KeepWeekly is above zero, and
// only managed names are ever forced. A run that failed to push leaves the local
// generations whole, and the next run sends them, since they are still missing on
// the remote.
func Push(ctx context.Context, o Options) ([]string, error) {
	r := o.repo(o.Dir)
	remote := o.remote()

	kinds := []string{"refs/heads/daily"}
	patterns := []string{"refs/heads/daily/*"}
	if o.KeepWeekly > 0 {
		kinds = append(kinds, "refs/heads/weekly")
		patterns = append(patterns, "refs/heads/weekly/*")
	}
	local, err := branchTips(ctx, r, append([]string{"for-each-ref", "--format=%(objectname) %(refname)"}, kinds...)...)
	if err != nil {
		return nil, err
	}
	have, err := branchTips(ctx, r, append([]string{"ls-remote", "--heads", remote}, patterns...)...)
	if err != nil {
		return nil, err
	}
	var send []string
	for name, tip := range local {
		if have[name] != tip {
			send = append(send, name)
		}
	}
	sort.Strings(send)
	if len(send) == 0 {
		return nil, nil
	}
	args := []string{"push", "-q", remote}
	for _, name := range send {
		// Only a weekly branch is forced: it is cut again from the root as its week
		// goes on, and one machine writes to the remote (review R-262).
		spec := "refs/heads/" + name + ":refs/heads/" + name
		if IsWeeklyBranch(name) {
			spec = "+" + spec
		}
		args = append(args, spec)
	}
	if _, err := r.git(ctx, args...); err != nil {
		return nil, err
	}
	o.log().Info("git pushed", "remote", remote, "branches", strings.Join(send, ","))
	return send, nil
}

// branchTips runs a git command that prints "<hash> <ref>" or "<hash>\t<ref>"
// lines and returns the managed generation branches by name.
func branchTips(ctx context.Context, r repo, args ...string) (map[string]string, error) {
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	tips := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		hash, ref, ok := strings.Cut(strings.ReplaceAll(line, "\t", " "), " ")
		name := strings.TrimPrefix(ref, "refs/heads/")
		if ok && IsManagedBranch(name) {
			tips[name] = hash
		}
	}
	return tips, nil
}
