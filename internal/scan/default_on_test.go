//go:build gitleaks_default

package scan

import "testing"

// These tests read the standard gitleaks.toml that the gitleaks_default build
// embeds (fetched by `task fetch:gitleaks-config`).

func TestUseDefaultLoadsTheEmbeddedStandardRules(t *testing.T) {
	c := mustParse(t, `
[extend]
useDefault = true
[[rules]]
id = "own"
regex = '''OWN[0-9]+'''
`)
	if n := len(c.rules); n < 100 {
		t.Fatalf("loaded %d rules, want the full standard set (>100) and the file's own", n)
	}
	if got := c.Scan("db.t.c", "token AKIAIOSFODNN7ABCDEFG here"); len(got) == 0 {
		t.Errorf("the standard rules found nothing in an AWS access key id")
	}
	if got := c.Scan("db.t.c", "OWN123"); len(got) == 0 {
		t.Errorf("the file's own rule did not fire")
	}
}

func TestUseDefaultReplacesAStandardRuleOfTheSameID(t *testing.T) {
	c := mustParse(t, `
[extend]
useDefault = true
[[rules]]
id = "aws-access-token"
regex = '''NOT-AN-AWS-KEY'''
`)
	if got := c.Scan("db.t.c", "AKIAIOSFODNN7ABCDEFG"); len(got) != 0 {
		t.Errorf("the standard aws-access-token still fires: %v", got)
	}
	if got := c.Scan("db.t.c", "NOT-AN-AWS-KEY"); len(got) != 1 {
		t.Errorf("the file's aws-access-token did not fire: %v", got)
	}
}

// The standard [allowlist] excludes file names such as *.bin and *.pdf. Read as
// a DB.TABLE.COLUMN path they would exempt columns of those names from every
// rule, so the standard rules must come without any path (B-206).
func TestEmbeddedStandardRulesKeepNoAllowlistPaths(t *testing.T) {
	c := mustParse(t, "[extend]\nuseDefault = true\n")
	for _, a := range c.global {
		if len(a.paths) != 0 {
			t.Errorf("a global allowlist kept paths: %v", a.paths)
		}
	}
	for _, r := range c.rules {
		for _, a := range r.allow {
			if len(a.paths) != 0 {
				t.Errorf("rule %s kept allowlist paths: %v", r.id, a.paths)
			}
			if a.and && len(a.paths)+len(a.regexes)+len(a.stopwords) == 0 {
				t.Errorf("rule %s kept an empty AND allowlist", r.id)
			}
		}
	}
	for _, col := range []string{"db.t.bin", "db.t.pdf", "db.go.sum", "db.t.exe"} {
		if got := c.Scan(col, "token AKIAIOSFODNN7ABCDEFG here"); len(got) == 0 {
			t.Errorf("column %s is exempt from the standard rules", col)
		}
	}
}

func TestEmbeddedStandardRulesEqualTheTestCopy(t *testing.T) {
	// The embedded file and the one the other tests load are the same file.
	if len(defaultRulesData) == 0 {
		t.Fatal("no standard rules are embedded")
	}
	std, err := Load(standardConfigPath(t))
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, "[extend]\nuseDefault = true\n")
	// Only the rules that have nothing but a file-name path are left out.
	want := 0
	for _, r := range std.rules {
		if r.regex != nil {
			want++
		}
	}
	if len(c.rules) != want {
		t.Errorf("rules = %d, want %d", len(c.rules), want)
	}
	if len(c.global) != 0 {
		t.Errorf("the standard global allowlists were merged into the config: %d", len(c.global))
	}
	for _, r := range c.rules {
		if r.path != nil {
			t.Errorf("standard rule %s kept its file-name path", r.id)
		}
	}
}

// The standard global allowlist belongs to the standard rules: with the
// built-in rules next to them, a value that holds "false" is still an e-mail
// address.
func TestStandardGlobalAllowlistDoesNotHideOtherRules(t *testing.T) {
	c := mustParse(t, "[extend]\nuseDefault = true\nuseBuiltin = ['pii']\n")
	if got := c.Scan("db.t.c", "falsetto@example.com"); len(got) == 0 {
		t.Errorf("the standard allowlist hid a built-in finding")
	}
}
