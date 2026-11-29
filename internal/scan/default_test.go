package scan

import (
	"errors"
	"slices"
	"testing"
)

// useStandard replaces the standard rule set that [extend] useDefault = true
// reads, for one test, so that the behavior of useDefault is checked without the
// downloaded file and in a build without the gitleaks_default tag.
func useStandard(t *testing.T, src string) {
	t.Helper()
	old := loadDefaultRules
	loadDefaultRules = func() (*Config, error) { return parseDefault([]byte(src)) }
	t.Cleanup(func() { loadDefaultRules = old })
}

func ruleIDs(c *Config) []string {
	var ids []string
	for _, r := range c.rules {
		ids = append(ids, r.id)
	}
	return ids
}

const stdSample = `
title = "std"
[allowlist]
paths = ['''\.bin$''']
regexes = ['''^AAA999$''']
[[rules]]
id = "std-a"
regex = '''AAA[0-9]+'''
[[rules]]
id = "std-file"
regex = '''FILE[0-9]+'''
path = '''\.php$'''
[[rules]]
id = "std-file-only"
path = '''\.p12$'''
[[rules]]
id = "pii-email"
regex = '''STANDARD-EMAIL'''
[[rules]]
id = "shared"
regex = '''STANDARD-SHARED'''
`

func TestUseDefaultAddsTheStandardRulesBelowTheUsersOwn(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, `
[extend]
useDefault = true
[[rules]]
id = "own"
regex = '''OWN[0-9]+'''
[[rules]]
id = "shared"
regex = '''OWN-SHARED'''
`)
	// The standard rules come first; a rule of the file replaces the standard
	// rule with the same id and takes the file's position.
	want := []string{"std-a", "std-file", "pii-email", "own", "shared"}
	if got := ruleIDs(c); !slices.Equal(got, want) {
		t.Fatalf("rule ids = %v, want %v", got, want)
	}
	if got := c.Scan("db.t.c", "x OWN-SHARED y"); len(got) != 1 || got[0].RuleID != "shared" {
		t.Errorf("the file's rule did not win: %v", got)
	}
	if got := c.Scan("db.t.c", "x STANDARD-SHARED y"); len(got) != 0 {
		t.Errorf("the replaced standard rule still fires: %v", got)
	}
	if got := c.Scan("db.t.c", "AAA123"); len(got) != 1 || got[0].RuleID != "std-a" {
		t.Errorf("the standard rule did not fire: %v", got)
	}
}

func TestUseDefaultFalseAddsNothing(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, "[extend]\nuseDefault = false\n[[rules]]\nid = 'r'\nregex = 'a'\n")
	if got := ruleIDs(c); !slices.Equal(got, []string{"r"}) {
		t.Errorf("rule ids = %v, want [r]", got)
	}
}

func TestUseDefaultAlone(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, "[extend]\nuseDefault = true\n")
	// std-file-only has only a file-name path, which means nothing for a column.
	if got := ruleIDs(c); !slices.Equal(got, []string{"std-a", "std-file", "pii-email", "shared"}) {
		t.Errorf("rule ids = %v", got)
	}
}

// The order of priority is the file, then the built-in sets, then the standard rules.
func TestUseDefaultWithUseBuiltinPrefersBuiltinOverStandard(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, "[extend]\nuseDefault = true\nuseBuiltin = ['pii']\n")
	var email *rule
	for _, r := range c.rules {
		if r.id == "pii-email" {
			if email != nil {
				t.Fatalf("pii-email appears twice")
			}
			email = r
		}
	}
	if email == nil || email.regex.String() == "STANDARD-EMAIL" {
		t.Fatalf("the standard pii-email beat the built-in one: %v", email)
	}
	if !slices.Contains(ruleIDs(c), "std-a") {
		t.Errorf("the standard rules are missing: %v", ruleIDs(c))
	}
}

func TestUseDefaultWithDisabledRules(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, "[extend]\nuseDefault = true\ndisabledRules = ['std-a']\n")
	if slices.Contains(ruleIDs(c), "std-a") {
		t.Errorf("std-a was not disabled: %v", ruleIDs(c))
	}
	wantContains(t, parseErr(t, "[extend]\nuseDefault = true\ndisabledRules = ['nope']\n"), `"nope"`, "disabledRules")
}

// A rule that the standard set has but this program leaves out (it has only a
// file-name path) is still a rule of the standard set: a gitleaks config that
// disables it by its id is valid, and loads.
func TestUseDefaultDisabledRulesMayNameAnOmittedRule(t *testing.T) {
	useStandard(t, stdSample)
	mustParse(t, "[extend]\nuseDefault = true\ndisabledRules = ['std-file-only']\n")
}

// The "no rules" error is left out only when the standard set could not be
// read (that is the reason there are none); any other problem keeps it.
func TestNoRulesIsReportedAlongWithOtherErrors(t *testing.T) {
	wantContains(t, parseErr(t, "[[rules]]\nid = 'bad'\nregex = '(unclosed'\n"), "invalid regex")
	// The bad rule still counts as a rule, so build the case with none at all.
	wantContains(t, parseErr(t, "[extend]\nuseBuiltin = ['nope']\n"), "unknown built-in", "no rules")
}

// The file-oriented paths of the standard allowlists are not carried over
// (spec 20.2, B-206), so a column called bin is still scanned; the other
// criteria of the allowlist stay.
func TestUseDefaultDropsAllowlistPaths(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, "[extend]\nuseDefault = true\n")
	if got := c.Scan("db.t.bin", "AAA123"); len(got) != 1 {
		t.Errorf("a column named bin is exempt from scanning: %v", got)
	}
	// The regexes of the same allowlist still apply, to the standard rules only:
	// a file's own rule (and a built-in one) is not weakened by them.
	if got := c.Scan("db.t.c", "AAA999"); len(got) != 0 {
		t.Errorf("the standard allowlist regexes were dropped too: %v", got)
	}
	c2 := mustParse(t, "[extend]\nuseDefault = true\n[[rules]]\nid='p'\nregex='AAA[0-9]+'\n")
	if got := c2.Scan("db.t.c", "AAA999"); len(got) != 1 || got[0].RuleID != "p" {
		t.Errorf("findings of AAA999 = %v, want the file's rule only", got)
	}
}

// The path of a standard rule is a file name too (`\.php$`). It is not carried
// over, so the regex of the rule is applied to every column; a rule that has
// only a path has nothing left and is dropped.
func TestUseDefaultDropsRulePaths(t *testing.T) {
	useStandard(t, stdSample)
	c := mustParse(t, "[extend]\nuseDefault = true\n")
	if got := c.Scan("db.t.notes", "FILE42"); len(got) != 1 || got[0].RuleID != "std-file" {
		t.Errorf("findings = %v, want std-file to apply to a column that is not a .php file", got)
	}
	for _, r := range c.rules {
		if r.path != nil {
			t.Errorf("rule %s kept its path", r.id)
		}
	}
}

func TestDropAllowlistPaths(t *testing.T) {
	c := mustParse(t, `
[allowlist]
paths = ['x']
regexes = ['^foo$']
[[allowlists]]
paths = ['only-paths']
[[rules]]
id = "a"
regex = 'a+'
[[rules.allowlists]]
paths = ['p']
[[rules]]
id = "b"
regex = 'b+'
[[rules.allowlists]]
condition = "AND"
paths = ['p']
regexes = ['q']
[[rules.allowlists]]
paths = ['p2']
stopwords = ['s']
`)
	c.dropAllowlistPaths()
	if len(c.global) != 1 || len(c.global[0].paths) != 0 || len(c.global[0].regexes) != 1 {
		t.Errorf("global allowlists = %+v, want one with the regexes only", c.global)
	}
	byID := map[string]*rule{}
	for _, r := range c.rules {
		byID[r.id] = r
	}
	if n := len(byID["a"].allow); n != 0 {
		t.Errorf("a path-only allowlist was kept (%d)", n)
	}
	// "b": the AND allowlist goes whole; the OR one keeps its stopwords.
	if n := len(byID["b"].allow); n != 1 || len(byID["b"].allow[0].paths) != 0 || len(byID["b"].allow[0].stopwords) != 1 {
		t.Errorf("b's allowlists = %+v", byID["b"].allow)
	}
}

// A key that a newer standard file brings and this build does not read is an
// error that names it, not a silently weaker rule set.
func TestParseDefaultUnsupportedKeyIsAnError(t *testing.T) {
	_, err := parseDefault([]byte("[[rules]]\nid = 'r'\nregex = 'a'\ncomposite = 1\n"))
	if err == nil {
		t.Fatal("parseDefault accepted an unknown key")
	}
	wantContains(t, err.Error(), "composite")
}

func TestUseDefaultFailureOfTheStandardSetIsReported(t *testing.T) {
	old := loadDefaultRules
	loadDefaultRules = func() (*Config, error) { return nil, errors.New("no standard rules here") }
	t.Cleanup(func() { loadDefaultRules = old })
	wantContains(t, parseErr(t, "[extend]\nuseDefault = true\n[[rules]]\nid = 'r'\nregex = 'a'\n"), "useDefault", "no standard rules here")
}
