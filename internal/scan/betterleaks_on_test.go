//go:build betterleaks_default

package scan

import (
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// useBetterleaks replaces the betterleaks default rules that [extend]
// useBetterleaks = true reads, for one test.
func useBetterleaks(t *testing.T, src string) {
	t.Helper()
	old := loadBetterleaksRules
	loadBetterleaksRules = func() (*Config, error) { return parseBetterleaks([]byte(src)) }
	t.Cleanup(func() { loadBetterleaksRules = old })
}

func hasRule(ms []Match, id string) bool {
	return slices.ContainsFunc(ms, func(m Match) bool { return m.RuleID == id })
}

const betterleaksFilterSample = `
title = "better"
prefilter = '''attributes["path"] == "x"'''
filter = '''matchesAny(finding["secret"], ["^GLOBAL-SKIP$"])'''
[[rules]]
id = "b-drop"
regex = '''DROP[0-9]+'''
filter = '''matchesAny(finding["secret"], ["^DROP1$"])'''
[[rules]]
id = "b-entropy"
regex = '''ENT[^ ]+'''
filter = '''entropy(finding["secret"]) < 2.0'''
[[rules]]
id = "b-path"
regex = '''PATHTEST'''
path = '''\.php$'''
[[rules]]
id = "b-file-only"
path = '''\.p12$'''
[[rules]]
id = "b-keys"
regex = '''KEYS([0-9]+)'''
confidence = "low"
filter = '''setConfidence("high") == "high" && false'''
validate = '''true'''
analyze = '''true'''
revoke = '''true'''
components = [{ id = "b-drop", optional = true, within = "5L" }]
specificity = -10
skipReport = true
valueGroup = 1
[[rules]]
id = "b-ratio"
regex = '''RATIO[0-9]+'''
filter = '''tokenRatio(finding["secret"]) >= 2.5'''
[[rules]]
id = "b-global"
regex = '''GLOBAL-SKIP'''
`

func TestUseBetterleaksLoadsRulesAndFilters(t *testing.T) {
	useBetterleaks(t, betterleaksFilterSample)
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	ids := ruleIDs(c)
	for _, id := range []string{"b-drop", "b-entropy", "b-path", "b-keys", "b-ratio", "b-global"} {
		if !slices.Contains(ids, id) {
			t.Errorf("rule %s is missing from %v", id, ids)
		}
	}
	// A rule that has only a file-name path has nothing to look for in a value.
	if slices.Contains(ids, "b-file-only") {
		t.Errorf("the path-only rule was imported: %v", ids)
	}
	for _, r := range c.rules {
		if r.path != nil {
			t.Errorf("rule %s kept its file-name path", r.id)
		}
	}
	if got := c.Scan("db.t.x", "PATHTEST"); !hasRule(got, "b-path") {
		t.Errorf("PATHTEST = %v, want b-path (its path was dropped)", got)
	}
	// filter true drops the match, false keeps it.
	if got := c.Scan("db.t.c", "DROP1"); hasRule(got, "b-drop") {
		t.Errorf("DROP1 was not dropped by its filter: %v", got)
	}
	if got := c.Scan("db.t.c", "DROP2"); !hasRule(got, "b-drop") {
		t.Errorf("DROP2 = %v, want b-drop", got)
	}
	// entropy is byte-based: ENTあい has 9 bytes, byte entropy ~2.725 and
	// rune entropy with a byte-length denominator ~1.761, so a threshold of
	// 2.0 keeps only the byte-based value.
	if got := c.Scan("db.t.c", "ENTあい"); !hasRule(got, "b-entropy") {
		t.Errorf("ENTあい = %v, want b-entropy kept by byte-based entropy", got)
	}
	// tokenRatio is always false in the imported rule set (0 >= 2.5 is false).
	if got := c.Scan("db.t.c", "RATIO1"); !hasRule(got, "b-ratio") {
		t.Errorf("RATIO1 = %v, want b-ratio kept", got)
	}
	// The betterleaks top-level filter drops the match of any rule.
	if got := c.Scan("db.t.c", "GLOBAL-SKIP"); len(got) != 0 {
		t.Errorf("GLOBAL-SKIP = %v, want no finding from the top-level filter", got)
	}
	// The keys read and dropped for the imported set do not stop a match.
	if got := c.Scan("db.t.c", "KEYS123"); !hasRule(got, "b-keys") {
		t.Errorf("KEYS123 = %v, want b-keys", got)
	}
	// disabledRules may name a rule that the import left out.
	mustParse(t, "[extend]\nuseBetterleaks = true\ndisabledRules = ['b-file-only']\n")
}

func TestUseBetterleaksEmbeddedRules(t *testing.T) {
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if n := len(c.rules); n != 505 {
		t.Fatalf("loaded %d rules, want the 505 of betterleaks v2.0.3 after dropping path-only p12/pfx", n)
	}
	if len(c.filters) != 1 {
		t.Errorf("top-level filters = %d, want 1", len(c.filters))
	}
	if slices.Contains(ruleIDs(c), "pkcs12-file") {
		t.Error("the path-only rule pkcs12-file was imported")
	}
	filtered := 0
	for _, r := range c.rules {
		if r.path != nil {
			t.Errorf("rule %s kept its file-name path", r.id)
		}
		if r.filter != nil {
			filtered++
		}
	}
	if filtered < 400 {
		t.Errorf("only %d rules have a filter, want the betterleaks default set", filtered)
	}
	value := "token AKIAIOSFODNN7ABCDEFG here"
	first := c.Scan("db.t.c", value)
	if len(first) == 0 {
		t.Fatal("the embedded betterleaks rules found nothing in an AWS access key id")
	}
	for range 5 {
		if got := c.Scan("db.t.c", value); !reflect.DeepEqual(got, first) {
			t.Fatalf("findings changed between runs: %+v vs %+v", got, first)
		}
	}

	// The top-level filter of the imported set applies to the built-in rules
	// and the file's own rules too.
	withBetter := mustParse(t, "[extend]\nuseBetterleaks = true\nuseBuiltin = ['pii']\n")
	email := "abcdefghijklmnopqrstuvwxyz@x.io"
	if got := withBetter.Scan("db.t.c", email); len(got) != 0 {
		t.Errorf("the betterleaks top-level filter did not drop the built-in finding: %v", got)
	}
	withoutBetter := mustParse(t, "[extend]\nuseBuiltin = ['pii']\n")
	if got := withoutBetter.Scan("db.t.c", email); len(got) == 0 {
		t.Error("the built-in rule did not fire without betterleaks")
	}
	own := mustParse(t, "[extend]\nuseBetterleaks = true\n[[rules]]\nid = 'own'\nregex = '''^abcdefghijklmnopqrstuvwxyz$'''\n")
	if got := own.Scan("db.t.c", "abcdefghijklmnopqrstuvwxyz"); len(got) != 0 {
		t.Errorf("the betterleaks top-level filter did not drop the file's own finding: %v", got)
	}
}

func TestUserFiltersApplyTopLevelAndRule(t *testing.T) {
	c := mustParse(t, `
filter = '''containsAny(finding["secret"], ["topdrop"])'''
[[rules]]
id = "r"
regex = '''[a-z]+'''
filter = '''matchesAny(finding["secret"], ["^ruledrop$"])'''
`)
	if got := c.Scan("db.t.c", "topdrop"); len(got) != 0 {
		t.Errorf("topdrop = %v, want dropped by the top-level filter", got)
	}
	if got := c.Scan("db.t.c", "ruledrop"); len(got) != 0 {
		t.Errorf("ruledrop = %v, want dropped by the rule filter", got)
	}
	if got := c.Scan("db.t.c", "keep"); len(got) != 1 || got[0].RuleID != "r" {
		t.Errorf("keep = %v, want the rule r", got)
	}
	// attributes is empty and the finding fields are available to the filter.
	c2 := mustParse(t, `
[[rules]]
id = "v"
regex = '''abc'''
filter = '''len(attributes) == 0 && finding["match"] == "abc" && finding["fragment_raw"][finding["match_start_idx"]:finding["match_end_idx"]] == "abc"'''
`)
	if got := c2.Scan("db.t.c", "abc"); len(got) != 0 {
		t.Errorf("abc = %v, want dropped when the fields and empty attributes hold", got)
	}
}

func TestUserFilterErrors(t *testing.T) {
	cases := map[string]struct {
		src  string
		want []string
	}{
		"top-level tokenRatio": {`
filter = '''tokenRatio(finding["secret"]) >= 2.5'''
[[rules]]
id = "r"
regex = 'a'
`, []string{"tokenRatio"}},
		"rule tokenRatio": {`
[[rules]]
id = "r"
regex = 'a'
filter = '''tokenRatio(finding["secret"]) >= 2.5'''
`, []string{"r", "tokenRatio"}},
		"unknown function": {`
[[rules]]
id = "r"
regex = 'a'
filter = '''frobnicate(finding["secret"]) == "x"'''
`, []string{"r", "frobnicate"}},
		"now()": {`
[[rules]]
id = "r"
regex = 'a'
filter = '''now() == now()'''
`, []string{"r", "now"}},
		"invalid syntax": {`
[[rules]]
id = "r"
regex = 'a'
filter = '''((('''
`, []string{"r", "filter"}},
		"prefilter still unsupported": {`
prefilter = '''true'''
[[rules]]
id = "r"
regex = 'a'
`, []string{"prefilter"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wantContains(t, parseErr(t, tc.src), tc.want...)
		})
	}
}

func TestFilterEvaluationFailureWarnsAndKeepsTheFinding(t *testing.T) {
	cases := map[string]string{
		"rule filter": `
[[rules]]
id = "badfilter"
regex = '''[a-z]+'''
filter = '''findMatch(finding["secret"], "(") == ""'''
`,
		"top-level filter": `
filter = '''findMatch(finding["secret"], "(") == ""'''
[[rules]]
id = "badfilter"
regex = '''[a-z]+'''
`,
	}
	const value = "secretvalueneverinlog"
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			c := mustParse(t, src)
			var logs strings.Builder
			log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			got := c.WithLogger(log).Scan("db.t.c", value)
			if !hasRule(got, "badfilter") {
				t.Fatalf("the finding was dropped when the filter failed: %v", got)
			}
			out := logs.String()
			for _, want := range []string{"filter expression failed", "badfilter"} {
				if !strings.Contains(out, want) {
					t.Errorf("warning %q does not contain %q", out, want)
				}
			}
			if strings.Contains(out, value) {
				t.Errorf("warning %q contains the scanned value", out)
			}
		})
	}
}

const betterleaksPrioritySample = `
[[rules]]
id = "std-a"
regex = '''BETTER-STD-A'''
[[rules]]
id = "pii-email"
regex = '''BETTER-EMAIL'''
[[rules]]
id = "shared"
regex = '''BETTER-SHARED'''
[[rules]]
id = "only-better"
regex = '''ONLY-BETTER'''
`

// The priority is gitleaks standard, then betterleaks, then the built-in sets,
// then the file's own rules; a stronger rule replaces the weaker one and takes
// the stronger rule's place.
func TestBetterleaksPriorityOrder(t *testing.T) {
	useStandard(t, stdSample)
	useBetterleaks(t, betterleaksPrioritySample)
	c := mustParse(t, `
[extend]
useDefault = true
useBetterleaks = true
useBuiltin = ["pii"]
[[rules]]
id = "shared"
regex = '''OWN-SHARED'''
`)
	want := []string{
		"std-file",
		"std-a", "only-better",
		"pii-email", "pii-phone-jp", "pii-phone-intl", "pii-postal-jp",
		"pii-credit-card", "pii-my-number", "pii-ipv4", "pii-ipv6",
		"shared",
	}
	if got := ruleIDs(c); !slices.Equal(got, want) {
		t.Fatalf("rule ids =\n%v\nwant\n%v", got, want)
	}
	if got := c.Scan("db.t.c", "FILE42"); len(got) != 1 || got[0].RuleID != "std-file" {
		t.Errorf("FILE42 = %v, want std-file", got)
	}
	if got := c.Scan("db.t.c", "BETTER-STD-A"); len(got) != 1 || got[0].RuleID != "std-a" {
		t.Errorf("BETTER-STD-A = %v, want std-a from betterleaks", got)
	}
	if got := c.Scan("db.t.c", "AAA123"); len(got) != 0 {
		t.Errorf("the standard std-a still fires: %v", got)
	}
	if got := c.Scan("db.t.c", "a@b.io"); len(got) != 1 || got[0].RuleID != "pii-email" {
		t.Errorf("a@b.io = %v, want the built-in pii-email", got)
	}
	if got := c.Scan("db.t.c", "BETTER-EMAIL"); len(got) != 0 {
		t.Errorf("the betterleaks pii-email still fires: %v", got)
	}
	if got := c.Scan("db.t.c", "OWN-SHARED"); len(got) != 1 || got[0].RuleID != "shared" {
		t.Errorf("OWN-SHARED = %v, want the file's shared", got)
	}
	if got := c.Scan("db.t.c", "BETTER-SHARED"); len(got) != 0 {
		t.Errorf("the betterleaks shared still fires: %v", got)
	}
}

func TestBetterleaksTopFilterAppliesToAllRules(t *testing.T) {
	useBetterleaks(t, `
filter = '''containsAny(finding["secret"], ["@"])'''
[[rules]]
id = "b"
regex = '''BBB'''
`)
	c := mustParse(t, `
[extend]
useBetterleaks = true
useBuiltin = ["pii"]
[[rules]]
id = "own"
regex = '''[a-z]+@[a-z]+\.io'''
`)
	if got := c.Scan("db.t.c", "a@b.io"); len(got) != 0 {
		t.Errorf("the top-level filter did not drop the built-in finding: %v", got)
	}
	if got := c.Scan("db.t.c", "x@y.io"); len(got) != 0 {
		t.Errorf("the top-level filter did not drop the file's own finding: %v", got)
	}
	if got := c.Scan("db.t.c", "BBB"); len(got) != 1 || got[0].RuleID != "b" {
		t.Errorf("BBB = %v, want b kept", got)
	}
}
