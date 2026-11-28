package gitgen

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func at(rfc3339 string) func() time.Time {
	t, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		panic(err)
	}
	return func() time.Time { return t }
}

func opts(dir, now string) Options {
	return Options{Dir: dir, Message: "mysqldance: dump app", Now: at(now)}
}

func commit(t *testing.T, o Options, written ...string) Result {
	t.Helper()
	res, err := Commit(context.Background(), o, written)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return res
}

func TestCommitRootIsFixed(t *testing.T) {
	isolateGit(t)
	var roots []string
	for range 2 {
		dir := t.TempDir()
		writeFile(t, dir, "a.sql", "x\n")
		res := commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
		root := runGit(t, dir, "rev-parse", res.Branch+"^")
		if root != RootCommit {
			t.Fatalf("root = %s, want RootCommit %s", root, RootCommit)
		}
		if got := runGit(t, dir, "rev-parse", root+"^{tree}"); got != EmptyTree {
			t.Fatalf("root tree = %s, want the empty tree", got)
		}
		if got := runGit(t, dir, "log", "-1", "--date=raw", "--format=%ad|%cd|%an|%P", root); got != "0 +0000|0 +0000|mysqldance|" {
			t.Fatalf("root = %q", got)
		}
		roots = append(roots, root)
	}
	if roots[0] != roots[1] {
		t.Fatalf("roots differ: %v", roots)
	}
}

func TestCommitInitsRepo(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	res := commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	if !res.Created {
		t.Fatal("Created = false for a new branch")
	}
	for path, want := range map[string]string{
		filepath.Join(".git", "info", "exclude"):    ".mysqldance.lock",
		filepath.Join(".git", "info", "attributes"): "* -text",
	} {
		b, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(b), want+"\n") != 1 {
			t.Fatalf("%s: want exactly one %q line, got %q", path, want, b)
		}
	}
	if got := runGit(t, dir, "config", "core.autocrlf"); got != "false" {
		t.Fatalf("core.autocrlf = %q", got)
	}
	for _, name := range []string{".gitignore", ".gitattributes"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Fatalf("%s was written into the working tree", name)
		}
	}
}

func TestCommitInfoFilesNotDuplicated(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	commit(t, opts(dir, "2026-11-29T03:00:00Z"), "a.sql")
	b, err := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), ".mysqldance.lock"); n != 1 {
		t.Fatalf("exclude has %d lock lines", n)
	}
}

func TestCommitFirstGeneration(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	writeFile(t, dir, "b.sql", "y\n")
	res := commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql", "b.sql")
	if res.Branch != "daily/2026-11-28" {
		t.Fatalf("Branch = %s", res.Branch)
	}
	if got := runGit(t, dir, "rev-parse", "HEAD"); got != res.Commit {
		t.Fatalf("HEAD = %s, Result.Commit = %s", got, res.Commit)
	}
	if got := runGit(t, dir, "symbolic-ref", "HEAD"); got != "refs/heads/daily/2026-11-28" {
		t.Fatalf("HEAD points to %s", got)
	}
	if got := runGit(t, dir, "ls-tree", "--name-only", "HEAD"); got != "a.sql\nb.sql" {
		t.Fatalf("tree = %q", got)
	}
	// 2026-11-28T03:00:00Z is 1795834800.
	if got := runGit(t, dir, "log", "-1", "--date=raw", "--format=%ad|%cd|%s"); got != "1795834800 +0000|1795834800 +0000|mysqldance: dump app" {
		t.Fatalf("commit = %q", got)
	}
	if got := runGit(t, dir, "rev-parse", "HEAD^{tree}"); got != res.Tree {
		t.Fatalf("tree = %s, Result.Tree = %s", got, res.Tree)
	}
}

func TestCommitSecondDayStartsFromRoot(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	writeFile(t, dir, "a.sql", "y\n")
	res := commit(t, opts(dir, "2026-11-29T03:00:00Z"), "a.sql")
	if got := runGit(t, dir, "rev-parse", res.Branch+"^"); got != RootCommit {
		t.Fatalf("parent = %s, want the root", got)
	}
	if got := runGit(t, dir, "merge-base", "daily/2026-11-28", "daily/2026-11-29"); got != RootCommit {
		t.Fatalf("merge-base = %s, want the root", got)
	}
}

func TestCommitNewDayWithSameTreeStillCommits(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	res := commit(t, opts(dir, "2026-11-29T03:00:00Z"), "a.sql")
	if !res.Created || res.Unchanged {
		t.Fatalf("Created=%v Unchanged=%v", res.Created, res.Unchanged)
	}
	if got := runGit(t, dir, "rev-parse", "daily/2026-11-28^{tree}"); got != res.Tree {
		t.Fatalf("trees differ: %s vs %s", got, res.Tree)
	}
}

func TestCommitSameDayNoChange(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	first := commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	second := commit(t, opts(dir, "2026-11-28T15:00:00Z"), "a.sql")
	if !second.Unchanged || second.Created {
		t.Fatalf("Created=%v Unchanged=%v", second.Created, second.Unchanged)
	}
	if second.Commit != first.Commit {
		t.Fatalf("tip moved: %s -> %s", first.Commit, second.Commit)
	}
}

func TestCommitSameDayChange(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	first := commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	writeFile(t, dir, "a.sql", "y\n")
	second := commit(t, opts(dir, "2026-11-28T15:00:00Z"), "a.sql")
	if second.Unchanged {
		t.Fatal("Unchanged for a changed tree")
	}
	if got := runGit(t, dir, "rev-parse", second.Commit+"^"); got != first.Commit {
		t.Fatalf("parent = %s, want the first commit %s", got, first.Commit)
	}
}

func TestCommitDeletedFileIsRecorded(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	writeFile(t, dir, "b.sql", "y\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql", "b.sql")
	if err := os.Remove(filepath.Join(dir, "b.sql")); err != nil {
		t.Fatal(err)
	}
	commit(t, opts(dir, "2026-11-28T15:00:00Z"), "a.sql")
	if got := runGit(t, dir, "ls-tree", "--name-only", "HEAD"); got != "a.sql" {
		t.Fatalf("tree = %q", got)
	}
}

func TestCommitLockFileNotInTree(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	writeFile(t, dir, ".mysqldance.lock", "")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	if got := runGit(t, dir, "ls-tree", "--name-only", "HEAD"); got != "a.sql" {
		t.Fatalf("tree = %q", got)
	}
}

func TestCommitIgnoredFileIsError(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	writeFile(t, dir, ".gitignore", "*.sql\n")
	_, err := Commit(context.Background(), opts(dir, "2026-11-28T03:00:00Z"), []string{"a.sql"})
	wantErr(t, err, "a.sql")
	if out := runGit(t, dir, "branch", "--list", "daily/*"); out != "" {
		t.Fatalf("a branch was made: %q", out)
	}
}

func TestCommitUTCDayBoundary(t *testing.T) {
	isolateGit(t)
	t.Setenv("TZ", "Asia/Tokyo")
	jst := time.FixedZone("JST", 9*3600)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 11, 28, 23, 59, 59, 0, time.UTC).In(jst), "daily/2026-11-28"},
		{time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC).In(jst), "daily/2026-11-29"},
	} {
		c := c
		o := Options{Dir: dir, Message: "m", Now: func() time.Time { return c.at }}
		if got := commit(t, o, "a.sql").Branch; got != c.want {
			t.Fatalf("at %s: branch %s, want %s", c.at, got, c.want)
		}
	}
	// 2026-11-28T23:59:59Z is 1795910399, stored with +0000 whatever the host zone.
	if got := runGit(t, dir, "log", "-1", "--date=raw", "--format=%ad", "daily/2026-11-28"); got != "1795910399 +0000" {
		t.Fatalf("author date = %s", got)
	}
}

func TestCommitExistingEmptyRepo(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
}

func TestCommitLeavesUserRefs(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	initRepo(t, dir)
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "mine")
	runGit(t, dir, "tag", "v1")
	main := runGit(t, dir, "rev-parse", "main")
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	if got := runGit(t, dir, "rev-parse", "main"); got != main {
		t.Fatalf("main moved: %s -> %s", main, got)
	}
	if got := runGit(t, dir, "rev-parse", "v1^{commit}"); got != main {
		t.Fatalf("v1 moved: %s", got)
	}
}

func TestCommitFileNames(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	names := []string{"a b.sql", "日本語.sql", `q"uote.sql`}
	for _, n := range names {
		writeFile(t, dir, n, "x\n")
	}
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), names...)
	got := strings.Split(runGit(t, dir, "-c", "core.quotePath=false", "ls-tree", "--name-only", "HEAD"), "\n")
	if len(got) != 3 {
		t.Fatalf("tree = %q", got)
	}
}

func TestCommitGC(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.sql", "x\n")
	commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql")
	if out := runGit(t, dir, "count-objects", "-v"); !strings.Contains(out, "count: 0\n") {
		t.Fatalf("loose objects remain:\n%s", out)
	}
	if out := runGit(t, dir, "reflog", "--all"); out != "" {
		t.Fatalf("reflog is not empty: %q", out)
	}
}

func TestCommitDeterministicTree(t *testing.T) {
	isolateGit(t)
	var trees []string
	for range 2 {
		dir := t.TempDir()
		writeFile(t, dir, "a.sql", "x\n")
		writeFile(t, dir, "b.sql", "y\n")
		trees = append(trees, commit(t, opts(dir, "2026-11-28T03:00:00Z"), "a.sql", "b.sql").Tree)
	}
	if trees[0] != trees[1] {
		t.Fatalf("trees differ: %v", trees)
	}
}
