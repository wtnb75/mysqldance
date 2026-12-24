package dump

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mysqldance/internal/gitgen"
	"mysqldance/internal/mask"
	"mysqldance/internal/source"
)

// isolateGit skips the test without git and hides the user's git configuration;
// the global config it leaves holds an identity.
func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	cfg := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = Test\n\temail = test@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	for _, k := range gitgen.ScrubbedEnv() {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	// The tests expect SHA-1, whatever the default of the developer or of git is.
	t.Setenv("GIT_DEFAULT_HASH", "sha1")
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func fixedNow(rfc3339 string) func() time.Time {
	tm, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		panic(err)
	}
	return func() time.Time { return tm }
}

// The git checks come before the connection, so a directory that cannot hold
// generations is refused without a database and without creating it.
func TestRunGitPreflightBeforeConnect(t *testing.T) {
	isolateGit(t)
	parent := t.TempDir()
	runGit(t, parent, "init", "-q")
	out := filepath.Join(parent, "out")
	err := Run(context.Background(), Options{
		Source: source.Config{Host: "127.0.0.1", Port: 1, User: "nobody"},
		DBs:    []string{"d"},
		OutDir: out,
		Git:    &gitgen.Options{},
	})
	if err == nil || !strings.Contains(err.Error(), "own git repository") {
		t.Fatalf("err = %v, want the own-repository refusal", err)
	}
	if !errors.Is(err, ErrGitPreflight) || errors.Is(err, ErrGeneration) {
		t.Fatalf("err = %v, want ErrGitPreflight and not ErrGeneration (nothing was dumped)", err)
	}
	if strings.Contains(err.Error(), "preflight") {
		t.Fatalf("the error text repeats the record's name: %v", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("the output directory was created (stat err %v)", statErr)
	}
}

// The copies of the files in .git are closed to whoever the files are closed to
// (--file-mode): the directory gets the same classes, with x where there is r.
// With the default mode there is nothing to limit.
func TestGitDirMode(t *testing.T) {
	for _, tt := range []struct{ file, want os.FileMode }{
		{0, 0}, {0o400, 0o700}, {0o600, 0o700}, {0o640, 0o750}, {0o604, 0o705}, {0o644, 0o755}, {0o660, 0o770},
		// A class that cannot read the files is shut out of the directory, whatever
		// else its file bits say: a bare x or w must not open .git to it.
		{0o610, 0o700}, {0o601, 0o700}, {0o020, 0o700}, {0o620, 0o700}, {0o611, 0o700},
	} {
		if got := gitDirMode(tt.file); got != tt.want {
			t.Errorf("gitDirMode(%04o) = %04o, want %04o", tt.file, got, tt.want)
		}
	}
}

// The day of a generation is the day the run started, even when the dump ran
// past midnight UTC, so the next day's run does not land on the same branch.
func TestGitOptionsUseTheStartOfTheRun(t *testing.T) {
	started := time.Date(2026, 11, 28, 23, 50, 0, 0, time.UTC)
	opt := Options{OutDir: "out", DBs: []string{"a", "b"}, FileMode: 0o400, Git: &gitgen.Options{Push: true}}
	g := gitOptions(opt, started)
	if got := g.Now(); !got.Equal(started) {
		t.Errorf("Now() = %s, want the start of the run %s", got, started)
	}
	if g.Dir != "out" || g.Message != "mysqldance: dump a b" || g.DirMode != 0o700 || !g.Push {
		t.Errorf("options = %+v", g)
	}
	if opt.Git.Dir != "" || opt.Git.Now != nil {
		t.Errorf("the caller's options were changed: %+v", opt.Git)
	}
	// A clock the caller sets (tests do) is kept.
	fixed := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	opt.Git.Now = func() time.Time { return fixed }
	if got := gitOptions(opt, started).Now(); !got.Equal(fixed) {
		t.Errorf("Now() = %s, want the caller's clock %s", got, fixed)
	}
}

func TestDefaultGitMessage(t *testing.T) {
	if got := defaultGitMessage([]string{"a", "b"}); got != "mysqldance: dump a b" {
		t.Fatalf("message = %q", got)
	}
}

// gitSQLFiles lists the .sql files of dir.
func gitSQLFiles(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestRunGitGeneration(t *testing.T) {
	isolateGit(t)
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1,'a'),(2,'b')")
	dir := filepath.Join(t.TempDir(), "out")
	run := func(now string) string {
		var log bytes.Buffer
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log),
			Git: &gitgen.Options{Now: fixedNow(now)}})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		return log.String()
	}

	log := run("2026-11-28T03:00:00Z")
	if !strings.Contains(log, "git generation committed") {
		t.Errorf("no generation record in the log:\n%s", log)
	}
	if got := runGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads"); got != "daily/2026-11-28" {
		t.Fatalf("branches = %q", got)
	}
	tree := strings.Fields(runGit(t, dir, "ls-tree", "--name-only", "HEAD"))
	if want := gitSQLFiles(t, dir); strings.Join(tree, ",") != strings.Join(want, ",") {
		t.Fatalf("tree holds %v, the directory has %v (the lock file must not be in it)", tree, want)
	}

	// The same day again, with a new row: a second commit on the same branch.
	e.exec(t, "INSERT INTO t VALUES (3,'later')")
	run("2026-11-28T15:00:00Z")
	if got := runGit(t, dir, "rev-list", "--count", "daily/2026-11-28"); got != "3" { // root and two dumps
		t.Fatalf("commits on the day's branch = %s, want 3", got)
	}

	// The next day: a branch of its own, cut from the root.
	e.exec(t, "INSERT INTO t VALUES (4,'newrow')")
	run("2026-11-29T03:00:00Z")
	if got := runGit(t, dir, "rev-parse", "daily/2026-11-29^"); got != gitgen.RootCommit {
		t.Fatalf("the next day's branch starts at %s, want the root", got)
	}
	if diff := runGit(t, dir, "diff", "daily/2026-11-28", "daily/2026-11-29"); !strings.Contains(diff, "newrow") {
		t.Fatalf("the diff between the days lacks the new row:\n%s", diff)
	}
}

func TestRunWithoutGitMakesNoRepository(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY)")
	dir := filepath.Join(t.TempDir(), "out")
	e.dump(t, dir, db)
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git exists without --git-commit (stat err %v)", err)
	}
}

// A run that fails --strict-rules has a complete dump but is not recorded.
func TestRunGitSkippedOnStrictRulesFailure(t *testing.T) {
	isolateGit(t)
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE users (id INT PRIMARY KEY, note VARCHAR(30) NULL)", "INSERT INTO users VALUES (1,NULL)")
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  "+db+".users.note:\n    use: fixed\n    value: hidden\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "out")
	var log bytes.Buffer
	err = Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Mask: rules, StrictRules: true,
		Log: testLogger(&log), Git: &gitgen.Options{Now: fixedNow("2026-11-28T03:00:00Z")}})
	if !errors.Is(err, ErrUnusedRules) {
		t.Fatalf("err = %v, want ErrUnusedRules", err)
	}
	if !strings.Contains(log.String(), "git generation skipped") {
		t.Errorf("the skip is not logged:\n%s", log.String())
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(statErr) {
		t.Errorf("a repository was made for a run that is not recorded (stat err %v)", statErr)
	}
}

// A git failure after the dump is in place is ErrGeneration, and the dump stays.
func TestRunGitFailureLeavesDumpInPlace(t *testing.T) {
	isolateGit(t)
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY)", "INSERT INTO t VALUES (1)")
	dir := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q")
	// The clock is read when the generation is recorded, after the checks, so a
	// lock made there makes the staging fail.
	now := func() time.Time {
		if err := os.WriteFile(filepath.Join(dir, ".git", "index.lock"), nil, 0o644); err != nil {
			t.Error(err)
		}
		return fixedNow("2026-11-28T03:00:00Z")()
	}
	var log bytes.Buffer
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log),
		Git: &gitgen.Options{Now: now}})
	if !errors.Is(err, ErrGeneration) {
		t.Fatalf("err = %v, want ErrGeneration", err)
	}
	if len(gitSQLFiles(t, dir)) == 0 {
		t.Error("the dump is not in place after the git step failed")
	}
	if !strings.Contains(log.String(), `msg="dump finished"`) {
		t.Errorf("the dump did not finish before the git step:\n%s", log.String())
	}
}
