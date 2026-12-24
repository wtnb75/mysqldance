package mask

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// linkRoot makes root/here/link a link to ../real/dir, so that the system opens
// root/here/link/.. in root/real, while cleaning the path as text turns it into
// root/here.
func linkRoot(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows folds .. before it follows a link")
	}
	root := t.TempDir()
	for _, d := range []string{"here", filepath.Join("real", "dir")} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("..", "real", "dir"), filepath.Join(root, "here", "link")); err != nil {
		t.Fatal(err)
	}
	return root
}

// withSep joins the parts with the separator of the system, without cleaning
// the path: a ".." after a link must reach the system as written.
func withSep(parts ...string) string {
	return strings.Join(parts, string(filepath.Separator))
}

// checkMaskedByAA checks that the value was masked by the config whose rule
// has the prefix aa, not the one with bb.
func checkMaskedByAA(t *testing.T, plan *Plan) {
	t.Helper()
	got := srOne(t, plan, "v", "aa-123456 bb-654321")
	if strings.Contains(got, "123456") || !strings.Contains(got, "654321") {
		t.Errorf("got %q: the config read was not the one beside the file the path opens", got)
	}
}

// checkMaskedByBB checks the opposite: the config with the prefix bb was read.
func checkMaskedByBB(t *testing.T, plan *Plan) {
	t.Helper()
	got := srOne(t, plan, "v", "aa-123456 bb-654321")
	if !strings.Contains(got, "123456") || strings.Contains(got, "654321") {
		t.Errorf("got %q: the config read was not the one beside the written path", got)
	}
}

// A rule file named through "link/.." has its relative config read from the
// directory the system opens the rule file in (B-294).
func TestScanConfigOfRuleFileNamedThroughLinkDotDot(t *testing.T) {
	root := linkRoot(t)
	// here/link/../r.yaml opens real/r.yaml, beside real/a.toml (aa).
	scWrite(t, filepath.Join(root, "real", "a.toml"), scConfig("aa"))
	scWrite(t, filepath.Join(root, "real", "r.yaml"), scRules(map[string]string{"v": "config: a.toml"}))
	// here/a.toml is the decoy that cleaning the path as text would read.
	scWrite(t, filepath.Join(root, "here", "a.toml"), scConfig("bb"))
	t.Chdir(root)
	files, _ := scCount(t)
	plan, err := scResolve(t, withSep("here", "link", "..", "r.yaml"))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if *files != 1 {
		t.Errorf("loaded %d files, want 1", *files)
	}
	checkMaskedByAA(t, plan)
}

// A config named through "link/.." is read from the file the system opens
// (B-294).
func TestScanConfigNamedThroughLinkDotDot(t *testing.T) {
	root := linkRoot(t)
	// here/link/../a.toml opens real/a.toml (aa).
	scWrite(t, filepath.Join(root, "real", "a.toml"), scConfig("aa"))
	// here/a.toml is the decoy that cleaning the path as text would read.
	scWrite(t, filepath.Join(root, "here", "a.toml"), scConfig("bb"))
	scWrite(t, filepath.Join(root, "here", "rules.yaml"), scRules(map[string]string{
		"v": "config: " + withSep("link", "..", "a.toml"),
	}))
	plan, err := scResolve(t, filepath.Join(root, "here", "rules.yaml"))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	checkMaskedByAA(t, plan)
}

// A rule file that is itself a link keeps reading a relative config from the
// directory of the path it was named by, not the one the link points at.
func TestScanConfigRelativeToSymlinkedRuleFilePath(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"here", "real"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// real/a.toml is beside the file the link points at; here/a.toml is beside
	// the path the rule file was named by.
	scWrite(t, filepath.Join(root, "real", "a.toml"), scConfig("aa"))
	scWrite(t, filepath.Join(root, "here", "a.toml"), scConfig("bb"))
	scWrite(t, filepath.Join(root, "real", "r.yaml"), scRules(map[string]string{"v": "config: a.toml"}))
	if err := os.Symlink(filepath.Join(root, "real", "r.yaml"), filepath.Join(root, "here", "rules.yaml")); err != nil {
		t.Fatal(err)
	}
	plan, err := scResolve(t, filepath.Join(root, "here", "rules.yaml"))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	checkMaskedByBB(t, plan)
}

// A path with ".." and no link reads the same file as before (B-294).
func TestScanConfigRelativeWithDotDotWithoutLink(t *testing.T) {
	t.Run("rule file", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "here", "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		// here/sub/../r.yaml opens here/r.yaml, beside here/a.toml (aa).
		scWrite(t, filepath.Join(root, "here", "a.toml"), scConfig("aa"))
		scWrite(t, filepath.Join(root, "here", "r.yaml"), scRules(map[string]string{"v": "config: a.toml"}))
		t.Chdir(root)
		plan, err := scResolve(t, withSep("here", "sub", "..", "r.yaml"))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		checkMaskedByAA(t, plan)
	})
	t.Run("config", func(t *testing.T) {
		root := t.TempDir()
		sub := filepath.Join(root, "here", "sub")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		// here/sub/../a.toml opens here/a.toml (aa).
		scWrite(t, filepath.Join(root, "here", "a.toml"), scConfig("aa"))
		scWrite(t, filepath.Join(sub, "r.yaml"), scRules(map[string]string{"v": "config: " + withSep("..", "a.toml")}))
		plan, err := scResolve(t, filepath.Join(sub, "r.yaml"))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		checkMaskedByAA(t, plan)
	})
}
