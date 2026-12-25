// Package gitgen records a finished dump as a generation of a git repository
// that belongs to the output directory: one branch per day, each cut from the
// same empty root commit, so a branch can be deleted without leaving history
// behind. It calls the git binary, so the user's git configuration applies.
package gitgen

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Options configures the generation step.
type Options struct {
	// Dir is the output directory, which must be the top of its own repository.
	Dir string
	// Message is the commit message of a generation.
	Message string
	// Push sends the generations to Remote after they are recorded.
	Push bool
	// Remote is where Push sends them; empty means "origin".
	Remote string
	// KeepDaily, when above zero, is the number of daily branches to keep: the
	// managed ones with the newest names. The older ones are deleted after the
	// day is recorded. Zero keeps every branch.
	KeepDaily int
	// KeepWeekly, when above zero, makes a weekly branch for the ISO week of the
	// day (a copy of the day's tree) and is the number of weekly branches to keep:
	// the managed ones with the newest names. The older ones are deleted. Zero
	// makes no weekly branch and leaves the existing ones alone. Push sends the
	// weekly branches only when it is above zero.
	KeepWeekly int
	// Now is the clock that names the generation; nil means time.Now. The value
	// is used in UTC.
	Now func() time.Time
	// DirMode, when not zero, limits the permission of the .git directory to
	// these bits: bits that are not in it are taken away, and none is ever added,
	// so a stricter directory (a strict umask) stays as it is. The copies of the
	// files that git keeps are then no more readable than the files themselves,
	// which --file-mode may have made stricter than the umask would.
	DirMode os.FileMode
	// Log receives the progress records; nil discards them.
	Log *slog.Logger
	// Binary is the absolute path of the git executable every command of this
	// package runs; empty means "git" from PATH.
	Binary string
	// NoGCAggressive runs "git gc --prune=now" without --aggressive after the
	// generation. The default (false) runs "git gc --aggressive --prune=now":
	// it makes the pack smaller, at the cost of more time and memory.
	NoGCAggressive bool
}

// repo returns the runner of git in dir with the executable of these options.
func (o Options) repo(dir string) repo { return repo{dir: dir, bin: o.Binary} }

func (o Options) remote() string {
	if o.Remote == "" {
		return "origin"
	}
	return o.Remote
}

func (o Options) now() time.Time {
	if o.Now == nil {
		return time.Now().UTC()
	}
	return o.Now().UTC()
}

func (o Options) log() *slog.Logger {
	if o.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return o.Log
}

// repo runs git in one directory; an empty dir leaves git in the current one.
// bin is the executable; empty means "git" from PATH.
type repo struct{ dir, bin string }

// scrubbed are the variables that would point git at another repository, object
// store or ref namespace (as some do when the tool runs inside a hook), or
// "git config" at another file (GIT_CONFIG). They are the names of "git rev-parse --local-env-vars" without
// GIT_CONFIG_PARAMETERS and GIT_CONFIG_COUNT, which stay because they pass the
// user's settings (identity, credentials) through the environment, plus
// GIT_NAMESPACE, GIT_QUARANTINE_PATH and GIT_INTERNAL_SUPER_PREFIX (listed by
// older git only, whose commands such as "git config" die when it is set).
var scrubbed = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
	"GIT_CONFIG",
	"GIT_DIR",
	"GIT_GRAFT_FILE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_INTERNAL_SUPER_PREFIX",
	"GIT_NAMESPACE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_OBJECT_DIRECTORY",
	"GIT_PREFIX",
	"GIT_QUARANTINE_PATH",
	"GIT_REPLACE_REF_BASE",
	"GIT_SHALLOW_FILE",
	"GIT_WORK_TREE",
}

// ScrubbedEnv returns the names of the environment variables that git never
// sees from this package.
func ScrubbedEnv() []string { return slices.Clone(scrubbed) }

// git runs git with args and returns its output without the trailing newline.
func (r repo) git(ctx context.Context, args ...string) (string, error) {
	out, err := r.run(ctx, nil, "", args...)
	return strings.TrimRight(out, "\r\n"), err
}

// run runs git -C dir args (no -C when dir is empty) with extra environment variables and stdin, and
// returns the raw standard output. A failure carries the standard error.
func (r repo) run(ctx context.Context, env []string, stdin string, args ...string) (string, error) {
	bin := r.bin
	if bin == "" {
		bin = "git"
	}
	argv := args
	if r.dir != "" {
		argv = append([]string{"-C", r.dir}, args...)
	}
	cmd := exec.CommandContext(ctx, bin, argv...)
	// git never asks for a credential on a terminal: an unattended run (cron, a
	// service) would wait for a password nobody types. Every call gets it, so a
	// later command that can reach a remote is covered too; env comes last, so
	// the caller can still override it.
	cmd.Env = append(append(cleanEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0"), env...)
	// A cancel interrupts git, as Ctrl-C would, so it removes the lock files it
	// holds; the default is a kill, which leaves index.lock behind and stops the
	// next run at the preflight. A git that ignores the interrupt is killed after
	// the delay.
	cmd.Cancel = func() error {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			return cmd.Process.Kill() // no interrupt on this platform
		}
		return nil
	}
	cmd.WaitDelay = 10 * time.Second
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s: %w: %s", subcommand(args), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// gitPath returns a path printed by git (--git-dir, --git-path), which is
// relative to the directory git ran in unless it is absolute.
func (r repo) gitPath(ctx context.Context, args ...string) (string, error) {
	p, err := r.git(ctx, append([]string{"rev-parse"}, args...)...)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.dir, p)
	}
	return p, nil
}

// subcommand is the name of the git command in args, after any "-c name=value"
// options that come before it.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			i++
			continue
		}
		return args[i]
	}
	return ""
}

func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		drop := false
		for _, k := range scrubbed {
			if strings.HasPrefix(kv, k+"=") {
				drop = true
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
