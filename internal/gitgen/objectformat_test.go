package gitgen

import (
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// The fixed root and the empty tree of a SHA-256 repository, written out here so
// that a change of the constants is seen.
const (
	sha256Root      = "3a492f521bee4b3aa512593bc579ca207d5449a59fbb509257891aeb810dd744"
	sha256EmptyTree = "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"
)

const sha1Root = "c684cbfa6f56efe977b595a49607810dfca4bf9c"

// initSHA256 runs "git init" with args and the SHA-256 format on dir, and skips
// the test when this git cannot.
func initSHA256(t *testing.T, dir string, args ...string) {
	t.Helper()
	args = append([]string{"-C", dir, "init", "-q", "--object-format=sha256"}, args...)
	out, err := exec.Command("git", args...).CombinedOutput()
	if err == nil {
		return
	}
	if strings.Contains(string(out), "unknown option") {
		t.Skipf("this git cannot make a SHA-256 repository: %s", out)
	}
	t.Fatalf("git init: %v\n%s", err, out)
}

// assertRoot checks that the parent of branch in dir is root.
func assertRoot(t *testing.T, dir, branch, root string) {
	t.Helper()
	if got := runGit(t, dir, "rev-parse", branch+"^"); got != root {
		t.Fatalf("parent of %s = %s, want the root %s", branch, got, root)
	}
}

// A new output directory gets the object format the user's git makes by default.
func TestCommitNewRepoFollowsDefaultSHA256(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
	}{
		{"GIT_DEFAULT_HASH", map[string]string{"GIT_DEFAULT_HASH": "sha256"}},
		{"init.defaultObjectFormat", map[string]string{
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "init.defaultObjectFormat",
			"GIT_CONFIG_VALUE_0": "sha256",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			isolateGit(t)
			// It would win over init.defaultObjectFormat.
			if err := os.Unsetenv("GIT_DEFAULT_HASH"); err != nil {
				t.Fatal(err)
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			probe := t.TempDir()
			initRepo(t, probe)
			if runGit(t, probe, "rev-parse", "--show-object-format") != "sha256" {
				t.Skip("this git does not follow the setting")
			}
			out := t.TempDir()
			res := record(t, out, "2026-11-28T03:00:00Z", "x\n")
			if got := runGit(t, out, "rev-parse", "--show-object-format"); got != "sha256" {
				t.Fatalf("object format = %q, want sha256", got)
			}
			assertRoot(t, out, res.Branch, sha256Root)
			if got := runGit(t, out, "rev-parse", sha256Root+"^{tree}"); got != sha256EmptyTree {
				t.Fatalf("root tree = %s, want the empty tree", got)
			}
			assertGeneration(t, out, res, "x\n")
		})
	}
}

// The format is the one of the repository, not the user's default.
func TestCommitExistingSHA1RepoWithSHA256Default(t *testing.T) {
	isolateGit(t)
	out := t.TempDir()
	runGit(t, out, "init", "-q")
	t.Setenv("GIT_DEFAULT_HASH", "sha256")
	res := record(t, out, "2026-11-28T03:00:00Z", "x\n")
	assertRoot(t, out, res.Branch, sha1Root)
}

func TestCommitExistingSHA256Repo(t *testing.T) {
	isolateGit(t)
	out := t.TempDir()
	initSHA256(t, out)
	days := []struct{ now, body string }{
		{"2026-11-20T03:00:00Z", "a\n"}, // 2026-W47
		{"2026-11-27T03:00:00Z", "b\n"}, // 2026-W48
		{"2026-11-28T03:00:00Z", "c\n"},
		{"2026-11-30T03:00:00Z", "d\n"}, // 2026-W49
		{"2026-11-30T04:00:00Z", "e\n"}, // the same day again
	}
	var res Result
	for _, d := range days {
		writeFile(t, out, "a.sql", d.body)
		o := opts(out, d.now)
		o.KeepDaily, o.KeepWeekly = 2, 2
		if err := Preflight(context.Background(), o); err != nil {
			t.Fatalf("Preflight: %v", err)
		}
		res = commit(t, o, "a.sql")
	}
	want := "daily/2026-11-28\ndaily/2026-11-30\nweekly/2026-W48\nweekly/2026-W49"
	if got := runGit(t, out, "for-each-ref", "--format=%(refname:short)"); got != want {
		t.Fatalf("branches = %q, want %q", got, want)
	}
	assertRoot(t, out, "daily/2026-11-28", sha256Root)
	assertRoot(t, out, "daily/2026-11-30^", sha256Root)
	assertRoot(t, out, "weekly/2026-W48", sha256Root)
	assertRoot(t, out, "weekly/2026-W49", sha256Root)
	assertGeneration(t, out, res, "e\n")
}

func TestPushSHA256(t *testing.T) {
	isolateGit(t)
	bare := t.TempDir()
	initSHA256(t, bare, "--bare")
	dir := t.TempDir()
	initSHA256(t, dir)
	runGit(t, dir, "remote", "add", "origin", bare)

	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	o.KeepWeekly = 4
	res := commit(t, o, "a.sql")
	got := push(t, o)
	if want := []string{"daily/2026-11-28", "weekly/2026-W48"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed %v, want %v", got, want)
	}
	if remote := runGit(t, bare, "rev-parse", "daily/2026-11-28"); remote != res.Commit {
		t.Fatalf("remote tip %s, local %s", remote, res.Commit)
	}
	assertRoot(t, bare, "weekly/2026-W48", sha256Root)
	if got := push(t, o); len(got) != 0 {
		t.Fatalf("second push sent %v", got)
	}
	if err := DeleteRemote(context.Background(), o, []string{"daily/2026-11-28"}); err != nil {
		t.Fatalf("DeleteRemote: %v", err)
	}
	if got := runGit(t, bare, "for-each-ref", "--format=%(refname:short)"); got != "weekly/2026-W48" {
		t.Fatalf("remote branches = %q", got)
	}
}

// The developer's GIT_DEFAULT_HASH must not decide what the other tests see.
func TestIsolateGitPinsDefaultHash(t *testing.T) {
	t.Setenv("GIT_DEFAULT_HASH", "sha256")
	isolateGit(t)
	if v := os.Getenv("GIT_DEFAULT_HASH"); v != "sha1" {
		t.Fatalf("GIT_DEFAULT_HASH = %q after isolateGit, want sha1", v)
	}
}
