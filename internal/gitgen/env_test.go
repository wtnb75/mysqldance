package gitgen

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withEnv runs f with the variable set and unsets it again, so that the checks
// which follow look at the repositories as a user without the variable does.
func withEnv(t *testing.T, key, value string, f func()) {
	t.Helper()
	t.Setenv(key, value)
	defer func() {
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}()
	f()
}

// otherRepo makes a repository that holds one commit of a file with body.
func otherRepo(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	initRepo(t, dir)
	writeFile(t, dir, "a.sql", body)
	runGit(t, dir, "add", "a.sql")
	runGit(t, dir, "commit", "-q", "-m", "other")
	return dir
}

func refs(t *testing.T, dir string) string {
	t.Helper()
	return runGit(t, dir, "for-each-ref", "--format=%(objectname) %(refname)")
}

// record runs the preflight and records body as a generation of out.
func record(t *testing.T, out, now, body string) Result {
	t.Helper()
	writeFile(t, out, "a.sql", body)
	o := opts(out, now)
	if err := Preflight(context.Background(), o); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	return commit(t, o, "a.sql")
}

// assertGeneration checks that out alone holds the whole generation.
func assertGeneration(t *testing.T, out string, res Result, body string) {
	t.Helper()
	runGit(t, out, "fsck", "--full")
	if got := runGit(t, out, "rev-parse", res.Branch); got != res.Commit {
		t.Fatalf("%s = %s, want %s", res.Branch, got, res.Commit)
	}
	if got := runGit(t, out, "cat-file", "blob", res.Branch+":a.sql"); got != strings.TrimSpace(body) {
		t.Fatalf("a.sql = %q, want %q", got, body)
	}
}

func TestEnvObjectDirectoryLeavesOtherRepo(t *testing.T) {
	isolateGit(t)
	other := otherRepo(t, "other\n")
	before := refs(t, other)
	out := t.TempDir()
	var res Result
	withEnv(t, "GIT_OBJECT_DIRECTORY", filepath.Join(other, ".git", "objects"), func() {
		res = record(t, out, "2026-11-28T03:00:00Z", "x\n")
	})
	runGit(t, other, "fsck", "--full")
	if got := refs(t, other); got != before {
		t.Fatalf("other refs = %q, want %q", got, before)
	}
	assertGeneration(t, out, res, "x\n")
}

func TestEnvAlternateObjectDirectories(t *testing.T) {
	isolateGit(t)
	other := otherRepo(t, "x\n") // the same blob as the generation
	before := refs(t, other)
	out := t.TempDir()
	var res Result
	withEnv(t, "GIT_ALTERNATE_OBJECT_DIRECTORIES", filepath.Join(other, ".git", "objects"), func() {
		res = record(t, out, "2026-11-28T03:00:00Z", "x\n")
	})
	if got := refs(t, other); got != before {
		t.Fatalf("other refs = %q, want %q", got, before)
	}
	assertGeneration(t, out, res, "x\n")
}

func TestEnvCommonDir(t *testing.T) {
	isolateGit(t)
	other := otherRepo(t, "other\n")
	before := refs(t, other)
	out := t.TempDir()
	record(t, out, "2026-11-27T03:00:00Z", "w\n")
	var res Result
	withEnv(t, "GIT_COMMON_DIR", filepath.Join(other, ".git"), func() {
		res = record(t, out, "2026-11-28T03:00:00Z", "x\n")
	})
	if got := refs(t, other); got != before {
		t.Fatalf("other refs = %q, want %q", got, before)
	}
	assertGeneration(t, out, res, "x\n")
}

func TestEnvConfigFile(t *testing.T) {
	isolateGit(t)
	file := filepath.Join(t.TempDir(), "config")
	const body = "[core]\n\tautocrlf = true\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	var res Result
	withEnv(t, "GIT_CONFIG", file, func() {
		res = record(t, out, "2026-11-28T03:00:00Z", "x\n")
	})
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("GIT_CONFIG file = %q, want %q", got, body)
	}
	assertGeneration(t, out, res, "x\n")
}

func TestEnvQuarantinePath(t *testing.T) {
	isolateGit(t)
	out := t.TempDir()
	var res Result
	withEnv(t, "GIT_QUARANTINE_PATH", t.TempDir(), func() {
		res = record(t, out, "2026-11-28T03:00:00Z", "x\n")
	})
	assertGeneration(t, out, res, "x\n")
}

func TestEnvNamespacePush(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	bare := withRemote(t, dir)
	writeFile(t, dir, "a.sql", "x\n")
	o := opts(dir, "2026-11-28T03:00:00Z")
	var res Result
	withEnv(t, "GIT_NAMESPACE", "ns", func() {
		res = commit(t, o, "a.sql")
		push(t, o)
	})
	if got, want := refs(t, bare), res.Commit+" refs/heads/daily/2026-11-28"; got != want {
		t.Fatalf("remote refs = %q, want %q", got, want)
	}
}

// removed and kept are written out here: a test that walked scrubbed could not
// see a name that is missing from it.
func TestCleanEnv(t *testing.T) {
	removed := []string{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_OBJECT_DIRECTORY", "GIT_DIR",
		"GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE",
		"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
		"GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_QUARANTINE_PATH", "GIT_INTERNAL_SUPER_PREFIX",
	}
	kept := []string{
		"GIT_SSH_COMMAND=ssh", "GIT_ASKPASS=ask", "GIT_CONFIG_GLOBAL=g", "GIT_AUTHOR_NAME=a",
		"GIT_CONFIG_PARAMETERS='a.b=c'", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=a.b", "GIT_CONFIG_VALUE_0=c",
	}
	env := slices.Clone(kept)
	for _, k := range removed {
		env = append(env, k+"=x")
	}
	if got := cleanEnv(env); !slices.Equal(got, kept) {
		t.Fatalf("cleanEnv = %q, want %q", got, kept)
	}
}

// A variable that a newer git calls local to a repository has to be either
// removed or kept on purpose.
func TestLocalEnvVarsAreDecided(t *testing.T) {
	isolateGit(t)
	kept := []string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT"}
	for name := range strings.FieldsSeq(runGit(t, t.TempDir(), "rev-parse", "--local-env-vars")) {
		if !slices.Contains(scrubbed, name) && !slices.Contains(kept, name) {
			t.Errorf("%s is neither removed nor kept", name)
		}
	}
}
