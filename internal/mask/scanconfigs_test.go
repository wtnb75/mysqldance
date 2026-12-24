package mask

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mysqldance/internal/scan"
)

// scRules is a rule file that gives each column of shop.users the scan_replace
// transform with its argument line.
func scRules(args map[string]string) string {
	var b strings.Builder
	b.WriteString("version: 1\nrules:\n")
	for _, c := range []string{"v", "w", "u3", "t"} {
		if a, ok := args[c]; ok {
			b.WriteString("  shop.users." + c + ":\n    use: scan_replace\n    " + a + "\n")
		}
	}
	return b.String()
}

// scConfig is a rule file of scan with one rule that uses keywords, a secret
// group and an allowlist.
func scConfig(prefix string) string {
	return `[[rules]]
id = "token"
regex = '''` + prefix + `-([0-9]{6})'''
secretGroup = 1
keywords = ["` + prefix + `"]
[[rules.allowlists]]
regexes = ['''000000''']
`
}

func scWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// scCount counts the loads of scan rules during the test.
func scCount(t *testing.T) (files, builtins *int) {
	t.Helper()
	files, builtins = new(int), new(int)
	load, withBuiltin := loadScanConfig, builtinScanConfig
	t.Cleanup(func() { loadScanConfig, builtinScanConfig = load, withBuiltin })
	loadScanConfig = func(path string) (*scan.Config, error) {
		*files++
		return load(path)
	}
	builtinScanConfig = func(names ...string) (*scan.Config, error) {
		*builtins++
		return withBuiltin(names...)
	}
	return files, builtins
}

// scResolve loads the rule file at path and resolves it.
func scResolve(t *testing.T, path string) (*Plan, error) {
	t.Helper()
	reg := DefaultRegistry()
	r, err := Load(path, reg)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return r.Resolve(shapeCatalog(), reg, shapeSaltOf(t, shapeSalt))
}

func TestScanConfigIsLoadedOncePerResolve(t *testing.T) {
	dir := t.TempDir()
	scWrite(t, filepath.Join(dir, "a.toml"), scConfig("aa"))
	scWrite(t, filepath.Join(dir, "b.toml"), scConfig("bb"))
	if err := os.Symlink("a.toml", filepath.Join(dir, "link.toml")); err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(dir, "a.toml")
	tests := []struct {
		name            string
		args            map[string]string
		files, builtins int
	}{
		{"same file", map[string]string{"v": "config: a.toml", "w": "config: a.toml", "t": "config: a.toml"}, 1, 0},
		{"spellings of one file", map[string]string{"v": "config: a.toml", "w": "config: " + abs, "u3": "config: ./a.toml", "t": "config: link.toml"}, 1, 0},
		{"different files", map[string]string{"v": "config: a.toml", "w": "config: b.toml"}, 2, 0},
		{"same builtin", map[string]string{"v": "builtin: [pii, urls]", "w": "builtin: [pii, urls]", "t": "builtin: [pii, urls]"}, 0, 1},
		{"builtin in another order", map[string]string{"v": "builtin: [pii, urls]", "w": "builtin: [urls, pii]"}, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, "rules.yaml")
			scWrite(t, path, scRules(tt.args))
			files, builtins := scCount(t)
			if _, err := scResolve(t, path); err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if *files != tt.files || *builtins != tt.builtins {
				t.Errorf("loaded %d files and %d built-in sets, want %d and %d", *files, *builtins, tt.files, tt.builtins)
			}
		})
	}
}

// A rule file named by a relative path has a relative directory.
func TestScanConfigRelativeAndAbsoluteWithRelativeRuleFile(t *testing.T) {
	dir := t.TempDir()
	scWrite(t, filepath.Join(dir, "a.toml"), scConfig("aa"))
	scWrite(t, filepath.Join(dir, "rules.yaml"), scRules(map[string]string{
		"v": "config: a.toml", "w": "config: " + filepath.Join(dir, "a.toml"),
	}))
	t.Chdir(dir)
	files, _ := scCount(t)
	if _, err := scResolve(t, "rules.yaml"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if *files != 1 {
		t.Errorf("loaded %d files, want 1", *files)
	}
}

// The working directory is named through a link: ".." from it is the parent of
// the directory the link points at, not of the link.
func TestScanConfigKeyWithLinkedWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real", "sub")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	// Two different files: the one "../a.toml" opens, and the one beside link.
	scWrite(t, filepath.Join(root, "real", "a.toml"), scConfig("aa"))
	scWrite(t, filepath.Join(root, "a.toml"), scConfig("bb"))
	scWrite(t, filepath.Join(root, "real", "sub", "rules.yaml"), scRules(map[string]string{
		"v": "config: ../a.toml", "w": "config: " + filepath.Join(root, "a.toml"),
	}))
	t.Chdir(link)
	files, _ := scCount(t)
	if _, err := scResolve(t, "rules.yaml"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if *files != 2 {
		t.Errorf("loaded %d files, want 2", *files)
	}
}

// A name with a comma is not the list of the two names it looks like.
func TestScanConfigBuiltinKeyIsUnambiguous(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.yaml")
	scWrite(t, path, scRules(map[string]string{"v": "builtin: [pii, urls]", "w": `builtin: ["pii,urls"]`}))
	_, err := scResolve(t, path)
	if err == nil || !strings.Contains(err.Error(), "shop.users.w") {
		t.Fatalf("Resolve = %v, want an error for the column w", err)
	}
}

func TestScanConfigIsNotKeptAcrossResolves(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "a.toml")
	scWrite(t, config, scConfig("aa"))
	path := filepath.Join(dir, "rules.yaml")
	scWrite(t, path, scRules(map[string]string{"v": "config: a.toml"}))
	reg := DefaultRegistry()
	r, err := Load(path, reg)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	mask := func() string {
		plan, err := r.Resolve(shapeCatalog(), reg, shapeSaltOf(t, shapeSalt))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		return srOne(t, plan, "v", "aa-123456 bb-654321")
	}
	first := mask()
	if strings.Contains(first, "123456") || !strings.Contains(first, "654321") {
		t.Errorf("with the first file: %q", first)
	}
	scWrite(t, config, scConfig("bb"))
	second := mask()
	if !strings.Contains(second, "123456") || strings.Contains(second, "654321") {
		t.Errorf("after the file was rewritten: %q", second)
	}
}

// Columns that share one config mask their values at the same time (go test -race).
func TestScanConfigSharedIsSafeForConcurrentUse(t *testing.T) {
	dir := t.TempDir()
	scWrite(t, filepath.Join(dir, "a.toml"), scConfig("aa"))
	path := filepath.Join(dir, "rules.yaml")
	columns := []string{"v", "w", "t"}
	args := map[string]string{}
	for _, c := range columns {
		args[c] = "config: a.toml"
	}
	scWrite(t, path, scRules(args))
	files, _ := scCount(t)
	plan, err := scResolve(t, path)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if *files != 1 {
		t.Fatalf("loaded %d files, want 1 shared config", *files)
	}
	in := "AA-123456 aa-000000 aa-654321"
	var wg sync.WaitGroup
	for _, c := range columns {
		run := srRun(t, plan, c)
		want, err := run(&in)
		if err != nil {
			t.Fatal(err)
		}
		for range 4 {
			wg.Go(func() {
				for range 200 {
					got, err := run(&in)
					if err != nil || *got != *want {
						t.Errorf("column %s: concurrent run gave a different result (%v)", c, err)
						return
					}
				}
			})
		}
	}
	wg.Wait()
}
