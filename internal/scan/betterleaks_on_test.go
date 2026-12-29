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

func TestBetterleaksSkipReportIsNotReportedStandalone(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "hidden"
regex = '''HIDDEN[0-9]+'''
skipReport = true
[[rules]]
id = "shown"
regex = '''SHOWN[0-9]+'''
`)
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "HIDDEN123"); len(got) != 0 {
		t.Errorf("HIDDEN123 = %v, want nothing (skipReport)", got)
	}
	if got := c.Scan("db.t.c", "SHOWN123"); len(got) != 1 || got[0].RuleID != "shown" {
		t.Errorf("SHOWN123 = %v, want shown", got)
	}
}

func TestBetterleaksComponentsRequiredOptionalAndAcrossLines(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "owner"
regex = '''OWNER[0-9]+'''
components = [
  { id = "part-req" },
  { id = "part-opt", optional = true, within = "2L" },
]
[[rules]]
id = "part-req"
regex = '''REQ[0-9]+'''
skipReport = true
[[rules]]
id = "part-opt"
regex = '''OPT[0-9]+'''
skipReport = true
`)
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	// The required component is in the whole value.
	if got := c.Scan("db.t.c", "REQ1\nOWNER1"); len(got) != 1 || got[0].RuleID != "owner" {
		t.Errorf("required component present: %v, want owner", got)
	}
	// Without the required component the owner is dropped.
	if got := c.Scan("db.t.c", "OWNER1\nOPT1"); len(got) != 0 {
		t.Errorf("required component missing: %v, want nothing", got)
	}
	// The optional component is within 2 lines (the next line); it does not
	// gate the owner and is not reported itself.
	if got := c.Scan("db.t.c", "OWNER1\nREQ1 OPT1"); len(got) != 1 || got[0].RuleID != "owner" {
		t.Errorf("optional component within lines: %v, want owner only", got)
	}
	// An optional component two lines away is not paired, but the owner stays.
	if got := c.Scan("db.t.c", "OWNER1\nREQ1\nOPT1"); len(got) != 1 || got[0].RuleID != "owner" {
		t.Errorf("optional component outside lines: %v, want owner only", got)
	}
	// A required component outside its column window drops the owner.
	useBetterleaks(t, `
[[rules]]
id = "owner"
regex = '''OWNER[0-9]+'''
components = [{ id = "part", within = "3C" }]
[[rules]]
id = "part"
regex = '''PART[0-9]+'''
skipReport = true
`)
	c = mustParse(t, "[extend]\nuseBetterleaks = true\n")
	// OWNER1 is columns 1-6 (end column 6); 3C after reaches column 9.
	if got := c.Scan("db.t.c", "OWNER1 PART1"); len(got) != 1 || got[0].RuleID != "owner" {
		t.Errorf("PART1 within 3C: %v, want owner", got)
	}
	if got := c.Scan("db.t.c", "OWNER1 xxPART1"); len(got) != 0 {
		t.Errorf("PART1 outside 3C: %v, want nothing", got)
	}
}

func TestBetterleaksComponentRuleIsNotGatedByKeywords(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "owner"
regex = '''OWNER[0-9]+'''
components = [{ id = "part" }]
[[rules]]
id = "part"
regex = '''PART[0-9]+'''
keywords = ["absent-keyword"]
skipReport = true
`)
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "OWNER1 PART1"); len(got) != 1 || got[0].RuleID != "owner" {
		t.Errorf("component with an absent keyword: %v, want owner", got)
	}
}

func TestBetterleaksTrimsNewlinesForComponentWindow(t *testing.T) {
	// betterleaks locates the match end after trimming newlines (start +
	// len(trimmed match)): the owner is on line 1, not line 3.
	const sample = `
[[rules]]
id = "owner"
regex = '''OWNER\n\n'''
components = [{ id = "part", within = "%s" }]
[[rules]]
id = "part"
regex = '''PART[0-9]+'''
skipReport = true
`
	useBetterleaks(t, strings.Replace(sample, "%s", "2L", 1))
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "OWNER\n\nPART1"); len(got) != 0 {
		t.Errorf("component two lines from the trimmed end: %v, want nothing", got)
	}
	useBetterleaks(t, strings.Replace(sample, "%s", "3L", 1))
	c = mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "OWNER\n\nPART1"); len(got) != 1 || got[0].RuleID != "owner" {
		t.Errorf("component three lines from the trimmed end: %v, want owner", got)
	}
}

func TestBetterleaksComponentReferencesAreValidatedOnTheMergedConfig(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "owner"
regex = '''OWNER[0-9]+'''
components = [{ id = "part" }]
[[rules]]
id = "part"
regex = '''PART[0-9]+'''
skipReport = true
`)
	wantContains(t, parseErr(t, "[extend]\nuseBetterleaks = true\ndisabledRules = ['part']\n"), "owner", "part")
	// Disabling the owner too leaves no dangling reference.
	mustParse(t, "[extend]\nuseBetterleaks = true\ndisabledRules = ['owner', 'part']\n[[rules]]\nid = 'own'\nregex = '''OWN'''\n")
}

func TestBetterleaksRejectsAPathOnlyComponent(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "owner"
regex = '''OWNER[0-9]+'''
components = [{ id = "part" }]
[[rules]]
id = "part"
path = '''\.p12$'''
skipReport = true
`)
	wantContains(t, parseErr(t, "[extend]\nuseBetterleaks = true\n"), "owner", "part", "path-only")
}

func TestBetterleaksSpecificitySuppressesLowerFinding(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "low"
regex = '''LOW[0-9]+'''
[[rules]]
id = "high"
regex = '''HIGH-LOW[0-9]+'''
specificity = 10
[[rules]]
id = "same-a"
regex = '''SAME[0-9]+'''
[[rules]]
id = "same-b"
regex = '''SAME[0-9]+'''
`)
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	// high (HIGH-LOW123) contains the overlapping low match (LOW123) and its
	// specificity is higher, so only high and same-a/same-b are reported.
	if got := c.Scan("db.t.c", "HIGH-LOW123"); len(got) != 1 || got[0].RuleID != "high" {
		t.Errorf("HIGH-LOW123 = %v, want only high", got)
	}
	// A lower finding outside the high match stays.
	if got := c.Scan("db.t.c", "HIGH-LOW123 LOW456"); len(got) != 2 || got[0].RuleID != "low" || got[1].RuleID != "high" {
		t.Errorf("HIGH-LOW123 LOW456 = %v, want low and high", got)
	}
	// Equal specificity does not suppress.
	if got := c.Scan("db.t.c", "SAME1"); len(got) != 2 {
		t.Errorf("SAME1 = %v, want same-a and same-b (equal specificity)", got)
	}
}

func TestBetterleaksValueGroupSelectsTheSecret(t *testing.T) {
	useBetterleaks(t, `
[[rules]]
id = "vg"
regex = '''key=(a)?(b+)-(c+)'''
valueGroup = 2
`)
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "key=bb-ccc"); len(got) != 1 || got[0].Start != 4 || got[0].Length != 2 {
		t.Errorf("valueGroup 2: %+v, want bb at 4", got)
	}
	// valueGroup 1 is optional and absent: the value is empty.
	useBetterleaks(t, `
[[rules]]
id = "vg"
regex = '''key=(a)?(b+)'''
valueGroup = 1
`)
	c = mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "key=bb"); len(got) != 1 || got[0].Start != 0 || got[0].Length != 0 {
		t.Errorf("absent valueGroup: %+v, want an empty value", got)
	}
	// valueGroup 0 (absent) takes the first non-empty group.
	useBetterleaks(t, `
[[rules]]
id = "first"
regex = '''x:(a)?(b+)'''
`)
	c = mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "x:bb"); len(got) != 1 || got[0].Start != 2 || got[0].Length != 2 {
		t.Errorf("first non-empty group: %+v, want bb at 2", got)
	}
	// Newlines around the match are trimmed from the full match.
	useBetterleaks(t, `
[[rules]]
id = "trimmed"
regex = '''TRIMMED[0-9]+\n'''
`)
	c = mustParse(t, "[extend]\nuseBetterleaks = true\n")
	if got := c.Scan("db.t.c", "TRIMMED12\n"); len(got) != 1 || got[0].Start != 0 || got[0].Length != 9 {
		t.Errorf("trailing newline: %+v, want 9 bytes", got)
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
