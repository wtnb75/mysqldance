//go:build betterleaks_default

package dump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// The dump checks the rules with the logger of the run, so a filter of a
// scan_replace rule that fails to evaluate warns once, naming the rule and the
// kind of filter and never the value, while the match is still replaced.
func TestResolveMaskWarnsOnScanReplaceFilterFailure(t *testing.T) {
	dir := t.TempDir()
	config := `[[rules]]
id = "badfilter"
regex = '''[a-z]+@[a-z]+\.[a-z]+'''
filter = '''findMatch(finding["secret"], "(") == ""'''
`
	if err := os.WriteFile(filepath.Join(dir, "rules.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nrules:\n  d.t.s:\n    use: scan_replace\n    config: rules.toml\n"
	path := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Load(path, mask.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	plan, err := resolveMask(Options{Mask: rules, MaskSalt: &salt, Log: testLogger(&logs)}, streamCatalog())
	if err != nil {
		t.Fatalf("resolveMask: %v", err)
	}
	cols := []sqlvalue.Column{{Name: "id", TypeName: "INT"}, {Name: "s", TypeName: "VARCHAR"}}
	fn, err := plan.Table("d", "t", cols)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "alice@example.com"
	for range 3 {
		row := []sqlvalue.Value{
			sqlvalue.NewValue("INT", []byte("1"), false),
			sqlvalue.NewValue("VARCHAR", []byte(secret), false),
		}
		if err := fn(row); err != nil {
			t.Fatal(err)
		}
		if got := string(row[1].Bytes()); got == secret || strings.Contains(got, secret) {
			t.Errorf("the value was not replaced when the filter failed: %q", got)
		}
	}
	out := logs.String()
	if n := strings.Count(out, "filter expression failed"); n != 1 {
		t.Errorf("%d warnings, want 1:\n%s", n, out)
	}
	for _, want := range []string{"rule=badfilter", "filter=rule"} {
		if !strings.Contains(out, want) {
			t.Errorf("warning %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, secret) {
		t.Errorf("warning contains the scanned value: %q", out)
	}
}
