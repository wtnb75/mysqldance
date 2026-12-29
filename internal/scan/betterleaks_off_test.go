//go:build !betterleaks_default

package scan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Without the betterleaks_default tag neither the betterleaks rules nor the
// Expr filter evaluator are in the binary: useBetterleaks and a filter are
// errors that name the tag.
func TestUseBetterleaksWithoutTheTagIsAnError(t *testing.T) {
	msg := parseErr(t, "[extend]\nuseBetterleaks = true\n[[rules]]\nid = 'r'\nregex = 'a'\n")
	wantContains(t, msg, "useBetterleaks", "betterleaks_default")
	msg = parseErr(t, "[extend]\nuseBetterleaks = true\n")
	wantContains(t, msg, "useBetterleaks", "betterleaks_default")
}

func TestUseBetterleaksFalseWithoutTheTagIsFine(t *testing.T) {
	c := mustParse(t, "[extend]\nuseBetterleaks = false\n[[rules]]\nid = 'r'\nregex = 'a'\n")
	if len(c.rules) != 1 {
		t.Errorf("rules = %d, want 1", len(c.rules))
	}
}

func TestUserFilterWithoutTheTagIsAnError(t *testing.T) {
	cases := map[string]string{
		"rule filter": `
[[rules]]
id = "r"
regex = 'a'
filter = 'true'
`,
		"top-level filter": `
filter = 'true'
[[rules]]
id = "r"
regex = 'a'
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			msg := parseErr(t, src)
			wantContains(t, msg, "filter", "betterleaks_default")
		})
	}
}

// The untagged build (and the gitleaks_default-only build) must not link
// github.com/expr-lang/expr: the evaluator lives behind the betterleaks_default
// tag.
func TestUntaggedBuildDoesNotDependOnExpr(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not in PATH")
	}
	target := filepath.Join("..", "..", "cmd", "mysqldance")
	args := [][]string{{"list", "-deps", target}}
	if _, err := os.Stat("gitleaks/gitleaks.toml"); err == nil {
		args = append(args, []string{"list", "-tags=gitleaks_default", "-deps", target})
	}
	for _, a := range args {
		out, err := exec.Command(goBin, a...).CombinedOutput()
		if err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(a, " "), err, out)
		}
		if strings.Contains(string(out), "github.com/expr-lang/expr") {
			t.Errorf("go %s lists github.com/expr-lang/expr", strings.Join(a, " "))
		}
	}
}
