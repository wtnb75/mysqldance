package gitgen

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// wrapGit makes an executable outside PATH that records its arguments and runs
// the real git, and returns its path and the record file.
func wrapGit(t *testing.T) (bin, record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin, record = filepath.Join(dir, "git-custom"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + record + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, record
}

func TestBinaryRunsEveryStepWithoutGitInPath(t *testing.T) {
	isolateGit(t)
	bin, record := wrapGit(t)
	dir, bare := t.TempDir(), t.TempDir()
	runGit(t, bare, "init", "-q", "--bare")
	initRepo(t, dir)
	runGit(t, dir, "remote", "add", "origin", bare)
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())

	var logs bytes.Buffer
	day := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	o := Options{Dir: dir, Binary: bin, Push: true, KeepDaily: 1, KeepWeekly: 1,
		Now: func() time.Time { return day }, Log: slog.New(slog.NewTextHandler(&logs, nil))}
	ctx := context.Background()
	if err := Preflight(ctx, o); err != nil {
		t.Fatal(err)
	}
	var removed []string
	for i, body := range []string{"one\n", "two\n"} {
		day = time.Date(2026, 11, 1+7*i, 12, 0, 0, 0, time.UTC)
		writeFile(t, dir, "a.sql", body)
		res, err := Commit(ctx, o, []string{"a.sql"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Push(ctx, o); err != nil {
			t.Fatal(err)
		}
		if err := DeleteRemote(ctx, o, res.Removed); err != nil {
			t.Fatal(err)
		}
		removed = res.Removed
	}
	if len(removed) != 2 {
		t.Fatalf("removed = %v, want the older daily and weekly branches", removed)
	}

	calls, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--version", "rev-parse --show-toplevel", "commit-tree", "gc -q", "push -q origin refs/", "--delete"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("the given binary was not called with %q:\n%s", want, calls)
		}
	}
	if n := strings.Count(logs.String(), `msg="git binary"`); n != 1 {
		t.Errorf("%d records of the git binary, want 1:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "path="+bin+" version=") {
		t.Errorf("the record lacks the path %s and a version:\n%s", bin, logs.String())
	}

	t.Setenv("PATH", path)
	if got := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads"); got != "daily/2026-11-08\nweekly/2026-W45" {
		t.Errorf("remote branches = %q", got)
	}
}

func TestPreflightLogsGitFromPath(t *testing.T) {
	isolateGit(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimPrefix(runGit(t, t.TempDir(), "--version"), "git version ")
	var logs bytes.Buffer
	o := Options{Dir: filepath.Join(t.TempDir(), "out"), Log: slog.New(slog.NewJSONHandler(&logs, nil))}
	if err := Preflight(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	want := `"msg":"git binary","path":"` + real + `","version":"` + version + `"`
	if n := strings.Count(logs.String(), want); n != 1 {
		t.Fatalf("want one record with %s, got:\n%s", want, logs.String())
	}
}

func TestPreflightBadBinary(t *testing.T) {
	isolateGit(t)
	tmp := t.TempDir()
	writeFile(t, tmp, "plain", "#!/bin/sh\n")
	other := filepath.Join(tmp, "other")
	if err := os.WriteFile(other, []byte("#!/bin/sh\necho hello\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmp)
	for name, tt := range map[string]struct{ bin, want string }{
		"relative":       {"other", "absolute path"},
		"missing":        {filepath.Join(tmp, "none"), "--git-path"},
		"not executable": {filepath.Join(tmp, "plain"), "--git-path"},
		"directory":      {tmp, "--git-path"},
		"not git":        {other, "not git"},
	} {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("needs a shell script and permission bits")
			}
			dir := filepath.Join(t.TempDir(), "out")
			wantErr(t, Preflight(context.Background(), Options{Dir: dir, Binary: tt.bin}), tt.want)
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("Preflight created the output directory (stat err %v)", err)
			}
		})
	}
}

// The run may start in a directory it cannot enter (sudo -u from /root), so no
// check may depend on the current directory.
func TestPreflightFromUnsearchableCwd(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs permission bits that apply to this user")
	}
	isolateGit(t)
	out := filepath.Join(t.TempDir(), "out")
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.Chmod(cwd, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cwd, 0o700) })
	if err := Preflight(context.Background(), Options{Dir: out}); err != nil {
		t.Fatal(err)
	}
}
