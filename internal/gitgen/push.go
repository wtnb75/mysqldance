package gitgen

import (
	"context"
	"sort"
	"strings"
)

// Push sends the generation branches the remote lacks, or has at another
// commit, and returns their names in order. It never forces: a remote branch
// that is not an ancestor of the local one is an error, not an overwrite. A run
// that failed to push leaves the local generations whole, and the next run
// sends them, since they are still missing on the remote.
func Push(ctx context.Context, o Options) ([]string, error) {
	r := repo{o.Dir}
	remote := o.remote()

	local, err := branchTips(ctx, r, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/daily")
	if err != nil {
		return nil, err
	}
	have, err := branchTips(ctx, r, "ls-remote", "--heads", remote, "refs/heads/daily/*")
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
		args = append(args, "refs/heads/"+name+":refs/heads/"+name)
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
	for _, line := range strings.Split(out, "\n") {
		hash, ref, ok := strings.Cut(strings.ReplaceAll(line, "\t", " "), " ")
		name := strings.TrimPrefix(ref, "refs/heads/")
		if ok && IsManagedBranch(name) {
			tips[name] = hash
		}
	}
	return tips, nil
}
