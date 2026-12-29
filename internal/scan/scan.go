// Package scan reads gitleaks-compatible detection rules and applies them to
// the value of one column. It finds places where a value looks like personal
// information or a secret, so that they can be masked.
//
// The rules are the TOML of gitleaks 8.x, read for the keys that decide what
// is detected; see Parse for the exact set. A rule's path is matched against
// DB.TABLE.COLUMN instead of a file path.
//
// A finding says which rule matched and where in the value, never the matched
// text, so that a report cannot leak what it found.
package scan

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Match is one finding in a value: the id of the rule and the byte range of
// the secret within the value. The secret is the capture group named by the
// rule's secretGroup (or the first non-empty group, or the whole match). For a
// rule that has only a path, the range is the whole value.
type Match struct {
	RuleID string
	Start  int
	Length int
}

// Config is a parsed rule file.
type Config struct {
	rules   []*rule
	global  []*allowlist
	filters []*filterExpr
	// omitted are the ids of the imported rules that parseDefault and
	// parseBetterleaks leave out. A disabledRules that names one is not a typo,
	// so it is accepted.
	omitted []string
	// log receives a warning when a filter expression fails to evaluate. A
	// finding whose filter fails is kept.
	log *slog.Logger
	// byID and pos index the final rules: byID resolves a component reference,
	// pos gives a rule's place in c.rules for the order of the results.
	byID map[string]*rule
	pos  map[*rule]int
	// hasSpecificity, hasComponents and needsLoc skip the betterleaks
	// overlap work for configs that cannot use it (most are user/built-in
	// rules with no betterleaks rule).
	hasSpecificity bool
	hasComponents  bool
	needsLoc       bool
}

type rule struct {
	id          string
	regex       *regexp.Regexp // nil for a rule that has only a path
	path        *regexp.Regexp // nil if the rule has no path
	keywords    []string       // lower case
	entropy     float64
	secretGroup int
	validate    func(secret string) bool // nil: no check
	shape       ruleShape
	allow       []*allowlist
	filter      *filterExpr

	// Betterleaks default-set keys (unsupported in a file of the user):
	// betterleaks marks a rule of the imported default set, where valueGroup
	// has betterleaks' meaning and newlines around a match are trimmed.
	betterleaks bool
	valueGroup  int // 0: first non-empty group, else whole match
	skipReport  bool
	specificity int
	components  []ruleComponent
}

type ruleComponent struct {
	id       string
	optional bool
	window   componentWindow
}

type allowlist struct {
	and       bool
	target    string // "secret", "match" or "line": what the regexes are matched against
	paths     []*regexp.Regexp
	regexes   []*regexp.Regexp
	stopwords []string // lower case
}

// The structs below mirror the file. A key that is not a field here is
// reported by Parse, so a rule is never silently weakened by a key that this
// build does not understand.

type fileDoc struct {
	// Display only: read and dropped.
	Title      string `toml:"title"`
	MinVersion string `toml:"minVersion"`

	// Prefilter is a betterleaks key that is not supported (a value is not a
	// file name); it is decoded only so that it can be named in the error.
	Prefilter *string `toml:"prefilter"`
	// Filter is an Expr expression evaluated on every finding; true drops it.
	Filter *string `toml:"filter"`

	Extend     *extendDoc     `toml:"extend"`
	Allowlist  *allowlistDoc  `toml:"allowlist"`
	Allowlists []allowlistDoc `toml:"allowlists"`
	Rules      []ruleDoc      `toml:"rules"`
}

// extendDoc is the [extend] table. UseBuiltin and DisabledRules are read (see
// builtin.go), UseDefault (see default.go) and UseBetterleaks (see
// betterleaks.go). Path is a gitleaks key that is not supported (a rule file
// is self-contained); it is decoded only so that it can be named in the error.
type extendDoc struct {
	UseBuiltin     []string `toml:"useBuiltin"`
	DisabledRules  []string `toml:"disabledRules"`
	UseDefault     *bool    `toml:"useDefault"`
	UseBetterleaks *bool    `toml:"useBetterleaks"`
	Path           any      `toml:"path"`
}

// componentDoc is one entry of a rule's components list of the betterleaks
// default set.
type componentDoc struct {
	ID       string `toml:"id"`
	Optional bool   `toml:"optional"`
	Within   string `toml:"within"`
}

type ruleDoc struct {
	ID          string   `toml:"id"`
	Regex       string   `toml:"regex"`
	Path        string   `toml:"path"`
	Keywords    []string `toml:"keywords"`
	Entropy     float64  `toml:"entropy"`
	SecretGroup int      `toml:"secretGroup"`
	// Validate is not a gitleaks key: it names a check (see validate.go) that a
	// match must pass to count. gitleaks ignores it, so a file that uses it can
	// only give more detections there. In the betterleaks default set it is an
	// Expr expression, read and dropped there only.
	// A pointer, so that validate = "" is seen as written and refused, not read as absent.
	Validate *string `toml:"validate"`
	// Filter is an Expr expression evaluated on every match; true drops it.
	Filter *string `toml:"filter"`

	// Betterleaks keys that are read and dropped in the betterleaks default set
	// only; in a file of the user they are unsupported keys, named in an error.
	// Pointers so that a written key is told from an absent one.
	Confidence  *string         `toml:"confidence"`
	Analyze     *string         `toml:"analyze"`
	Revoke      *string         `toml:"revoke"`
	Components  *[]componentDoc `toml:"components"`
	Specificity *int            `toml:"specificity"`
	SkipReport  *bool           `toml:"skipReport"`
	ValueGroup  *int            `toml:"valueGroup"`

	Allowlist  *allowlistDoc  `toml:"allowlist"`
	Allowlists []allowlistDoc `toml:"allowlists"`

	// Display only: read and dropped.
	Description string   `toml:"description"`
	Tags        []string `toml:"tags"`
}

type allowlistDoc struct {
	Condition   string   `toml:"condition"`
	RegexTarget string   `toml:"regexTarget"`
	Paths       []string `toml:"paths"`
	Regexes     []string `toml:"regexes"`
	Stopwords   []string `toml:"stopwords"`

	// Display only: read and dropped.
	Description string `toml:"description"`
}

// Load reads the rule file at path and parses it; see Parse.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// WithLogger returns a copy of c that reports a filter expression that failed
// to evaluate to log. The finding is kept; the warning names the rule and never
// carries the scanned value. Without a logger the warning is dropped.
func (c *Config) WithLogger(log *slog.Logger) *Config {
	cp := *c
	cp.log = log
	return &cp
}

// Parse reads a gitleaks-compatible rule file. The keys it understands are
// those the standard gitleaks.toml uses to decide a detection:
//
//   - top level: title and minVersion (read and dropped), allowlist and
//     allowlists (the global allowlists), filter (an Expr expression that drops
//     a finding when it is true; betterleaks_default builds only), rules;
//   - a rule: id (required), regex, path, keywords, entropy, secretGroup,
//     filter (betterleaks_default builds only), allowlist and allowlists;
//     description and tags are read and dropped;
//   - an allowlist: regexes, regexTarget (secret, match or line), stopwords,
//     paths and condition (OR or AND); description is read and dropped.
//
// Any other key is an error that names the key: the file may be written for a
// feature that this build does not have (commits, targetRules, composite
// rules), and ignoring it would weaken a detection without a word. Of [extend],
// useBuiltin and disabledRules are read (see builtin.go), useDefault (see
// default.go) and useBetterleaks (see betterleaks.go); path and prefilter are
// not supported. A rule may also have the key validate, which is not gitleaks'.
// Every problem is reported together, one per line, each with the id of its
// rule.
func Parse(data []byte) (*Config, error) { return parse(data, false) }

type parseOpts struct {
	// noExtend is set for a rule set of this package, which cannot extend
	// anything.
	noExtend bool
	// betterleaks is set for the betterleaks default set: its components,
	// specificity, skipReport and valueGroup keys are applied, its validate,
	// analyze, revoke and confidence keys are read and dropped, its prefilter
	// is ignored, and tokenRatio is bound in its filter expressions.
	betterleaks bool
}

// parse is Parse; builtin is set for a rule set of this package, which cannot
// extend anything.
func parse(data []byte, builtin bool) (*Config, error) {
	return parseWith(data, parseOpts{noExtend: builtin})
}

func parseWith(data []byte, opts parseOpts) (*Config, error) {
	var doc fileDoc
	md, err := toml.Decode(string(data), &doc)
	if err != nil {
		return nil, fmt.Errorf("invalid TOML: %w", err)
	}
	p := &parser{}
	for _, k := range md.Undecoded() {
		p.errorf("unsupported key %q", k.String())
	}
	if md.IsDefined("prefilter") && !opts.betterleaks {
		p.errorf("unsupported key %q", "prefilter")
	}
	var ext extendDoc
	if doc.Extend != nil {
		ext = *doc.Extend
		if opts.noExtend {
			p.errorf("[extend] cannot be used in a built-in rule set")
		}
		if md.IsDefined("extend", "path") {
			p.errorf("[extend] path is not supported; put the rules in this file")
		}
	}
	c := &Config{}
	if doc.Filter != nil {
		if f, err := compileFilter(*doc.Filter, opts.betterleaks); err != nil {
			p.errorf("top-level filter: %v", err)
		} else {
			c.filters = append(c.filters, f)
		}
	}
	if doc.Allowlist != nil {
		c.global = append(c.global, p.allowlist(*doc.Allowlist, "allowlist"))
	}
	for i, a := range doc.Allowlists {
		c.global = append(c.global, p.allowlist(a, fmt.Sprintf("allowlists #%d", i+1)))
	}
	seen := map[string]bool{}
	for i, rd := range doc.Rules {
		label := fmt.Sprintf("rule #%d", i+1)
		if rd.ID == "" {
			p.errorf("%s: id is required", label)
		} else {
			label = fmt.Sprintf("rule %q", rd.ID)
			if seen[rd.ID] {
				p.errorf("%s: id appears twice", label)
			}
			seen[rd.ID] = true
		}
		c.rules = append(c.rules, p.rule(rd, label, opts.betterleaks))
	}
	p.applyExtend(c, ext)
	// Not when an imported set could not be read: that is the reason for the
	// lack, and a second message would only hide it.
	if len(c.rules) == 0 && !p.defaultFailed {
		p.errorf("the config has no rules")
	}
	c.buildIndex()
	// Component references are checked on the final rules: an imported set is
	// checked before [extend] removes rules, and disabledRules can remove a
	// component rule. betterleaks validates the merged configuration and
	// rejects a missing, path-only or nested component.
	for _, r := range c.rules {
		for _, comp := range r.components {
			target, ok := c.byID[comp.id]
			if !ok {
				p.errorf("%s: component %q: no rule has that id", r.id, comp.id)
				continue
			}
			if len(target.components) > 0 {
				p.errorf("%s: component %q must not itself have components", r.id, comp.id)
			}
			if target.regex == nil {
				p.errorf("%s: component %q: a path-only rule cannot be a component", r.id, comp.id)
			}
		}
	}
	if err := errors.Join(p.errs...); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) buildIndex() {
	c.byID = make(map[string]*rule, len(c.rules))
	c.pos = make(map[*rule]int, len(c.rules))
	c.hasSpecificity, c.hasComponents, c.needsLoc = false, false, false
	for i, r := range c.rules {
		c.byID[r.id] = r
		c.pos[r] = i
		if r.specificity != 0 {
			c.hasSpecificity = true
		}
		if len(r.components) > 0 {
			c.hasComponents = true
		}
		if r.betterleaks || r.specificity != 0 || len(r.components) > 0 {
			c.needsLoc = true
		}
	}
}

type parser struct {
	errs []error
	// defaultFailed is set when [extend] useDefault could not load the standard rules.
	defaultFailed bool
}

func (p *parser) errorf(format string, args ...any) {
	p.errs = append(p.errs, fmt.Errorf(format, args...))
}

func (p *parser) compile(expr, what string) *regexp.Regexp {
	re, err := regexp.Compile(expr)
	if err != nil {
		p.errorf("%s: invalid regex: %v", what, err)
		return nil
	}
	return re
}

func (p *parser) rule(rd ruleDoc, label string, betterleaks bool) *rule {
	r := &rule{id: rd.ID, entropy: rd.Entropy, secretGroup: rd.SecretGroup, betterleaks: betterleaks}
	if rd.Regex != "" {
		r.regex = p.compile(rd.Regex, label+": regex")
		if r.regex != nil {
			r.shape = shapeOf(rd.Regex, rd.SecretGroup)
		}
	}
	if rd.Path != "" {
		r.path = p.compile(rd.Path, label+": path")
	}
	if rd.Regex == "" && rd.Path == "" {
		p.errorf("%s: needs a regex or a path", label)
	}
	for _, k := range rd.Keywords {
		r.keywords = append(r.keywords, strings.ToLower(k))
	}
	if rd.Entropy < 0 {
		p.errorf("%s: entropy must not be negative", label)
	}
	groups := 0
	if r.regex != nil {
		groups = r.regex.NumSubexp()
	}
	if rd.SecretGroup < 0 || rd.SecretGroup > groups {
		p.errorf("%s: secretGroup %d is out of range (the regex has %d capture groups)", label, rd.SecretGroup, groups)
	}
	if rd.Filter != nil {
		if f, err := compileFilter(*rd.Filter, betterleaks); err != nil {
			p.errorf("%s: filter: %v", label, err)
		} else {
			r.filter = f
		}
	}
	if betterleaks {
		if rd.ValueGroup != nil {
			vg := *rd.ValueGroup
			switch {
			case vg < 0:
				p.errorf("%s: valueGroup %d must not be negative", label, vg)
			case r.regex == nil && vg != 0:
				p.errorf("%s: valueGroup needs a regex", label)
			case vg > groups:
				p.errorf("%s: valueGroup %d is out of range (the regex has %d capture groups)", label, vg, groups)
			default:
				r.valueGroup = vg
			}
		}
		if rd.SkipReport != nil {
			r.skipReport = *rd.SkipReport
		}
		if rd.Specificity != nil {
			r.specificity = *rd.Specificity
		}
		if rd.Components != nil {
			seen := map[string]bool{}
			for i, cd := range *rd.Components {
				clabel := fmt.Sprintf("%s: component #%d", label, i+1)
				if cd.ID == "" {
					p.errorf("%s: id is required", clabel)
					continue
				}
				clabel = fmt.Sprintf("%s component %q", label, cd.ID)
				if cd.ID == rd.ID {
					p.errorf("%s: a rule cannot reference itself as a component", clabel)
				}
				if seen[cd.ID] {
					p.errorf("%s: duplicate component", clabel)
					continue
				}
				seen[cd.ID] = true
				w, err := parseComponentWindow(cd.Within)
				if err != nil {
					p.errorf("%s: %v", clabel, err)
					continue
				}
				r.components = append(r.components, ruleComponent{id: cd.ID, optional: cd.Optional, window: w})
			}
		}
	}
	if !betterleaks {
		// Keys that only the betterleaks default set reads are unsupported in a
		// file of the user.
		if rd.Confidence != nil {
			p.errorf("%s: unsupported key %q", label, "confidence")
		}
		if rd.Analyze != nil {
			p.errorf("%s: unsupported key %q", label, "analyze")
		}
		if rd.Revoke != nil {
			p.errorf("%s: unsupported key %q", label, "revoke")
		}
		if rd.Components != nil {
			p.errorf("%s: unsupported key %q", label, "components")
		}
		if rd.Specificity != nil {
			p.errorf("%s: unsupported key %q", label, "specificity")
		}
		if rd.SkipReport != nil {
			p.errorf("%s: unsupported key %q", label, "skipReport")
		}
		if rd.ValueGroup != nil {
			p.errorf("%s: unsupported key %q", label, "valueGroup")
		}
		if rd.Validate != nil {
			if rd.Regex == "" {
				p.errorf("%s: validate needs a regex (it checks the secret that the regex found)", label)
			}
			if fn, ok := validators[*rd.Validate]; ok {
				r.validate = fn
			} else {
				p.errorf("%s: unknown validate %q (known: %s)", label, *rd.Validate, strings.Join(validatorNames(), ", "))
			}
		}
	}
	// The validate of the betterleaks default set is an Expr expression, not a
	// check name: it is read and dropped there.
	if rd.Allowlist != nil {
		r.allow = append(r.allow, p.allowlist(*rd.Allowlist, label+": allowlist"))
	}
	for i, a := range rd.Allowlists {
		r.allow = append(r.allow, p.allowlist(a, fmt.Sprintf("%s: allowlists #%d", label, i+1)))
	}
	return r
}

func (p *parser) allowlist(ad allowlistDoc, label string) *allowlist {
	a := &allowlist{target: "secret"}
	switch strings.ToUpper(ad.Condition) {
	case "", "OR":
	case "AND":
		a.and = true
	default:
		p.errorf("%s: condition must be OR or AND, got %q", label, ad.Condition)
	}
	switch ad.RegexTarget {
	case "":
	case "secret", "match", "line":
		a.target = ad.RegexTarget
	default:
		p.errorf("%s: regexTarget must be secret, match or line, got %q", label, ad.RegexTarget)
	}
	for _, s := range ad.Paths {
		if re := p.compile(s, label+": paths"); re != nil {
			a.paths = append(a.paths, re)
		}
	}
	for _, s := range ad.Regexes {
		if re := p.compile(s, label+": regexes"); re != nil {
			a.regexes = append(a.regexes, re)
		}
	}
	for _, s := range ad.Stopwords {
		a.stopwords = append(a.stopwords, strings.ToLower(s))
	}
	if len(ad.Paths)+len(ad.Regexes)+len(ad.Stopwords) == 0 {
		p.errorf("%s: needs at least one of paths, regexes or stopwords", label)
	}
	return a
}

// allowed reports whether the finding is allowlisted. With condition OR one
// criterion that holds is enough; with AND every criterion the allowlist
// names must hold. Stopwords are checked against the secret.
func (a *allowlist) allowed(path, secret, match string, line func() string) bool {
	hit := func(res []*regexp.Regexp, s string) bool {
		return slices.ContainsFunc(res, func(re *regexp.Regexp) bool { return re.MatchString(s) })
	}
	target := secret
	switch a.target {
	case "match":
		target = match
	case "line":
		// The caller passes the lines the match touches (see matchLines), or
		// the whole value for a rule without a regex (spec 20.2, R-204).
		target = line()
	}
	var checks []bool
	if len(a.paths) > 0 {
		checks = append(checks, hit(a.paths, path))
	}
	if len(a.regexes) > 0 {
		checks = append(checks, hit(a.regexes, target))
	}
	if len(a.stopwords) > 0 {
		lower := strings.ToLower(secret)
		checks = append(checks, slices.ContainsFunc(a.stopwords, func(w string) bool { return strings.Contains(lower, w) }))
	}
	if a.and {
		return len(checks) > 0 && !slices.Contains(checks, false)
	}
	return slices.Contains(checks, true)
}

// Scan applies the rules to one value. path is DB.TABLE.COLUMN. The findings
// are in the order of the rules in the file, and within a rule in the order of
// position, so the result is the same on every run.
func (c *Config) Scan(path, value string) []Match { return c.scan(path, value, true, true) }

// ScanColumn is Scan for the rules that have only a path (they flag a whole
// column), and ScanValue for the rules that have a regex. A caller that reads a
// column in pieces (the strings of a JSON document) asks the first once for the
// column and the second for each piece.
func (c *Config) ScanColumn(path, value string) []Match { return c.scan(path, value, false, true) }

// ScanValue: see ScanColumn.
func (c *Config) ScanValue(path, value string) []Match { return c.scan(path, value, true, false) }

type rawMatch struct {
	fullStart, fullEnd int
	filterEnd          int
	start, end         int
	secret             string
	matchText          string
}

// finding is one candidate match inside a scan. fullStart/fullEnd are the
// match location betterleaks uses for overlap and component distance (for a
// betterleaks rule the end is computed after trimming newlines); filterEnd is
// the end of the full regex match that filters see; start/end are the secret
// span after secretGroup/valueGroup and matchText is the full match text seen
// by filters.
type finding struct {
	rule       *rule
	ruleIndex  int
	fullStart  int
	fullEnd    int
	filterEnd  int
	start      int
	end        int
	secret     string
	matchText  string
	loc        matchLoc
	components []*finding
}

type scanCtx struct {
	c        *Config
	path     string
	value    string
	lower    string
	lowerSet bool
	lines    []int
	comp     map[*rule][]*finding
}

func (s *scanCtx) lowerValue() string {
	if !s.lowerSet {
		s.lower = strings.ToLower(s.value)
		s.lowerSet = true
	}
	return s.lower
}

func (s *scanCtx) lineOffsets() []int {
	if s.lines == nil {
		s.lines = appendLineOffsets(s.value)
	}
	return s.lines
}

func (c *Config) scan(path, value string, regexRules, pathRules bool) []Match {
	if value == "" {
		return nil
	}
	s := &scanCtx{c: c, path: path, value: value}
	order := make([]int, 0, len(c.rules))
	for i, r := range c.rules {
		if r.skipReport {
			continue
		}
		if (r.regex == nil && !pathRules) || (r.regex != nil && !regexRules) {
			continue
		}
		order = append(order, i)
	}
	if c.needsLoc {
		// betterleaks scans rules from the highest specificity down, keeping
		// the file order for equal specificity.
		slices.SortStableFunc(order, func(a, b int) int {
			return cmp.Compare(c.rules[b].specificity, c.rules[a].specificity)
		})
	}
	var accepted []*finding
	for _, ri := range order {
		r := c.rules[ri]
		raws := s.detectRaw(r, true)
		var ruleAccepted []*finding
		for _, rm := range raws {
			f := s.newFinding(r, ri, rm)
			if c.hasSpecificity || c.hasComponents {
				if s.suppressedByHigher(f, accepted) {
					continue
				}
			}
			if s.filteredAndAllowed(f) {
				continue
			}
			ruleAccepted = append(ruleAccepted, f)
		}
		if len(r.components) > 0 {
			ruleAccepted = s.processComponents(r, ruleAccepted)
		}
		accepted = append(accepted, ruleAccepted...)
	}
	var kept []*finding
	if c.hasComponents || c.hasSpecificity {
		used := map[componentIdentity]bool{}
		for _, f := range accepted {
			for _, comp := range f.components {
				used[componentKey(comp)] = true
			}
		}
		for _, f := range accepted {
			if used[componentKey(f)] {
				continue
			}
			if s.suppressedByOwner(f, accepted) {
				continue
			}
			kept = append(kept, f)
		}
	} else {
		kept = accepted
	}
	// The results stay in the order of the rules in the file, and within a
	// rule in the order of position.
	slices.SortStableFunc(kept, func(a, b *finding) int {
		return cmp.Compare(a.ruleIndex, b.ruleIndex)
	})
	out := make([]Match, len(kept))
	for i, f := range kept {
		out[i] = Match{RuleID: f.rule.id, Start: f.start, Length: f.end - f.start}
	}
	return out
}

// detectRaw finds the raw matches of r in the value. checkKeywords is false
// for a rule evaluated as a component: betterleaks invokes component rules
// directly, without the keyword dispatch that selects top-level rules.
func (s *scanCtx) detectRaw(r *rule, checkKeywords bool) []rawMatch {
	// The path is short and the cheapest test, so it goes before the
	// keywords, which lower-case the whole value.
	if r.path != nil && !r.path.MatchString(s.path) {
		return nil
	}
	if checkKeywords && len(r.keywords) > 0 {
		lower := s.lowerValue()
		if !slices.ContainsFunc(r.keywords, func(k string) bool { return strings.Contains(lower, k) }) {
			return nil
		}
	}
	if r.regex == nil {
		// A rule with only a path flags the whole column.
		return []rawMatch{{fullEnd: len(s.value), filterEnd: len(s.value), end: len(s.value), secret: s.value, matchText: s.value}}
	}
	var out []rawMatch
	add := func(loc []int) {
		rm, _, ok := s.rawForMatch(r, loc)
		if ok {
			out = append(out, rm)
		}
	}
	if r.secretGroup == 0 {
		for _, loc := range r.regex.FindAllStringSubmatchIndex(s.value, -1) {
			add(loc)
		}
		return out
	}
	// A rule with a secret group goes on from the end of the secret, not of
	// the match, so that the character that bounds it on the right can bound
	// the next value on the left.
	for from := 0; from <= len(s.value); {
		loc := r.find(s.value, from)
		if loc == nil {
			break
		}
		rm, next, ok := s.rawForMatch(r, loc)
		if ok {
			out = append(out, rm)
		}
		if next <= from {
			next = from + nextRune(s.value[from:])
		}
		from = next
	}
	return out
}

func (s *scanCtx) rawForMatch(r *rule, loc []int) (rawMatch, int, bool) {
	value := s.value
	if r.betterleaks {
		resume := loc[1]
		fullRaw := value[loc[0]:loc[1]]
		trimmed := strings.TrimLeft(fullRaw, "\n")
		secretFull := strings.TrimRight(trimmed, "\n")
		trimmedStart := loc[0] + len(fullRaw) - len(trimmed)
		start, end := trimmedStart, trimmedStart+len(secretFull)
		if r.valueGroup > 0 {
			g := r.valueGroup
			if loc[2*g] < 0 {
				start, end = 0, 0
			} else {
				start, end = loc[2*g], loc[2*g+1]
			}
		} else {
			for i := 2; i+1 < len(loc); i += 2 {
				if loc[i+1] > loc[i] {
					start, end = loc[i], loc[i+1]
					break
				}
			}
		}
		secret := value[start:end]
		if r.entropy != 0 && shannonEntropy(secret) <= r.entropy {
			return rawMatch{}, resume, false
		}
		return rawMatch{
			fullStart: loc[0], fullEnd: loc[0] + len(secretFull), filterEnd: loc[1],
			start: start, end: end,
			secret: secret, matchText: secretFull,
		}, resume, true
	}
	// A group that is absent or empty never hides a finding: the whole match
	// is reported instead.
	start, end := loc[0], loc[1]
	resume := loc[1]
	if g := r.secretGroup; g > 0 {
		if loc[2*g] >= 0 && loc[2*g+1] > loc[2*g] {
			start, end = loc[2*g], loc[2*g+1]
			resume = end
		}
	} else {
		for i := 2; i+1 < len(loc); i += 2 {
			if loc[i] >= 0 && loc[i+1] > loc[i] {
				start, end = loc[i], loc[i+1]
				break
			}
		}
	}
	if end <= start {
		return rawMatch{}, resume, false
	}
	secret := value[start:end]
	if r.entropy != 0 && shannonEntropy(secret) <= r.entropy {
		return rawMatch{}, resume, false
	}
	if r.validate != nil && !r.validate(secret) {
		// The regex takes the longest run, which may reach into digits that
		// follow a separator for a user rule. Take the longest start of it
		// that passes instead, and go on from there.
		e := shorten(value, start, end, r.shape.minDigits, r.validate)
		if e < 0 {
			return rawMatch{}, resume, false
		}
		if r.secretGroup > 0 {
			resume = e
		}
		end = e
		secret = value[start:end]
		loc = []int{loc[0], min(loc[1], end)}
		if r.entropy != 0 && shannonEntropy(secret) <= r.entropy {
			return rawMatch{}, resume, false
		}
	}
	return rawMatch{
		fullStart: loc[0], fullEnd: loc[1], filterEnd: loc[1],
		start: start, end: end,
		secret: secret, matchText: value[loc[0]:loc[1]],
	}, resume, true
}

func (s *scanCtx) newFinding(r *rule, ruleIndex int, rm rawMatch) *finding {
	f := &finding{
		rule:      r,
		ruleIndex: ruleIndex,
		fullStart: rm.fullStart,
		fullEnd:   rm.fullEnd,
		filterEnd: rm.filterEnd,
		start:     rm.start,
		end:       rm.end,
		secret:    rm.secret,
		matchText: rm.matchText,
	}
	if s.c.needsLoc {
		f.loc = locationAt(s.lineOffsets(), rm.fullStart, rm.fullEnd)
	}
	return f
}

// filteredAndAllowed applies the global and rule filters, then the allowlists.
func (s *scanCtx) filteredAndAllowed(f *finding) bool {
	c := s.c
	r := f.rule
	if len(c.filters) > 0 || r.filter != nil {
		finding := filterFinding(r, s.value, f.secret, f.matchText, f.fullStart, f.filterEnd, f.fullEnd)
		for _, filter := range c.filters {
			skip, err := filter.skip(finding)
			if err != nil {
				c.warnFilter(r.id, "global")
				continue
			}
			if skip {
				return true
			}
		}
		if r.filter != nil {
			skip, err := r.filter.skip(finding)
			if err != nil {
				c.warnFilter(r.id, "rule")
			} else if skip {
				return true
			}
		}
	}
	if len(r.allow) == 0 && len(c.global) == 0 {
		return false
	}
	line := func() string {
		if r.regex == nil {
			// A rule without a regex has no match line: the whole value
			// (spec 20.2, R-204).
			return s.value
		}
		return matchLines(s.value, f.fullStart, f.fullEnd)
	}
	return c.allowed(r, s.path, f.secret, f.matchText, line)
}

// processComponents pairs each primary match with its component matches and
// drops primaries whose required components are missing.
func (s *scanCtx) processComponents(r *rule, primaries []*finding) []*finding {
	if len(primaries) == 0 || len(r.components) == 0 {
		return primaries
	}
	componentMatches := make([][]*finding, len(r.components))
	for i, comp := range r.components {
		target := s.c.byID[comp.id]
		if target == nil {
			continue
		}
		componentMatches[i] = s.detectComponent(target)
	}
	offsets := s.lineOffsets()
	var out []*finding
	for _, p := range primaries {
		var matched []*finding
		ok := true
		for i, comp := range r.components {
			var sel []*finding
			for _, cf := range componentMatches[i] {
				if withinComponent(offsets, s.value, p.loc, cf.loc, comp.window) {
					sel = append(sel, cf)
				}
			}
			if len(sel) == 0 && !comp.optional {
				ok = false
				break
			}
			matched = append(matched, sel...)
		}
		if !ok {
			continue
		}
		p.components = matched
		out = append(out, p)
	}
	return out
}

// detectComponent returns the matches of a component rule inside the scanned
// value. A skipReport rule is evaluated here, and its own components are not
// expanded (as in betterleaks).
func (s *scanCtx) detectComponent(r *rule) []*finding {
	if s.comp == nil {
		s.comp = map[*rule][]*finding{}
	}
	if cached, ok := s.comp[r]; ok {
		return cached
	}
	var out []*finding
	for _, rm := range s.detectRaw(r, false) {
		f := s.newFinding(r, s.c.pos[r], rm)
		if s.filteredAndAllowed(f) {
			continue
		}
		out = append(out, f)
	}
	s.comp[r] = out
	return out
}

type componentIdentity struct {
	ruleID    string
	startLine int
	startCol  int
	endLine   int
	endCol    int
	secret    string
}

func componentKey(f *finding) componentIdentity {
	return componentIdentity{
		ruleID:    f.rule.id,
		startLine: f.loc.startLine,
		startCol:  f.loc.startCol,
		endLine:   f.loc.endLine,
		endCol:    f.loc.endCol,
		secret:    f.secret,
	}
}

func (s *scanCtx) suppresses(owner, f *finding) bool {
	if f.rule.id == owner.rule.id {
		return false
	}
	return owner.rule.specificity > f.rule.specificity &&
		locOverlap(f.loc, owner.loc) &&
		strings.Contains(owner.secret, f.secret)
}

func (s *scanCtx) suppressedByHigher(f *finding, owners []*finding) bool {
	if !s.c.hasSpecificity && !s.c.hasComponents {
		return false
	}
	for _, o := range owners {
		if s.suppresses(o, f) {
			return true
		}
		for _, comp := range o.components {
			if s.suppresses(comp, f) {
				return true
			}
		}
	}
	return false
}

func (s *scanCtx) suppressedByOwner(f *finding, owners []*finding) bool {
	for _, o := range owners {
		if s.suppresses(o, f) {
			return true
		}
		for _, comp := range o.components {
			if s.suppresses(comp, f) {
				return true
			}
		}
	}
	return false
}

// matchLines is the "line" an allowlist with regexTarget = "line" sees: every
// line of value that the match [start, end) touches, from the line holding its
// first byte to the line holding its last byte. Lines are split at "\n" only;
// a "\r" stays in the line. A match that ends with "\n" belongs to the line
// that "\n" ends, so the next line is not pulled in.
func matchLines(value string, start, end int) string {
	last := max(end-1, start)
	from := strings.LastIndexByte(value[:start], '\n') + 1
	to := len(value)
	if i := strings.IndexByte(value[last:], '\n'); i >= 0 {
		to = last + i
	}
	return value[from:to]
}

func (c *Config) allowed(r *rule, path, secret, match string, line func() string) bool {
	for _, a := range r.allow {
		if a.allowed(path, secret, match, line) {
			return true
		}
	}
	for _, a := range c.global {
		if a.allowed(path, secret, match, line) {
			return true
		}
	}
	return false
}

func (c *Config) warnFilter(ruleID, scope string) {
	if c.log == nil {
		return
	}
	c.log.Warn("filter expression failed; the finding is kept", "rule", ruleID, "filter", scope)
}

// filterFinding is the fixed-shape map that a filter expression sees as
// `finding`. start and end delimit the full regex match (the whole value for a
// rule that has only a path); lineEndAt is the match location end, which for
// a betterleaks rule is trimmed of surrounding newlines (so `line` follows
// the trimmed location while the offsets keep the full match);
// secret is what the rule reports; match is the full match text (trimmed of
// surrounding newlines for betterleaks rules).
func filterFinding(r *rule, value, secret, match string, start, end, lineEndAt int) map[string]any {
	lineStart := strings.LastIndexByte(value[:start], '\n') + 1
	lineEnd := len(value)
	if i := strings.IndexByte(value[lineEndAt:], '\n'); i >= 0 {
		lineEnd = lineEndAt + i
	}
	matchLineEnd := len(value)
	if i := strings.IndexByte(value[end:], '\n'); i >= 0 {
		matchLineEnd = end + i
	}
	return map[string]any{
		"secret":               secret,
		"match":                match,
		"line":                 value[lineStart:lineEnd],
		"rule_id":              r.id,
		"description":          "",
		"confidence":           "",
		"context":              "",
		"captures":             map[string]string{},
		"entropy":              "",
		"fragment_raw":         value,
		"match_start_idx":      start,
		"match_end_idx":        end,
		"match_line_start_idx": lineStart,
		"match_line_end_idx":   matchLineEnd,
	}
}

// shannonEntropy is the formula gitleaks uses: the frequency of each rune over
// the byte length of the string. The terms are summed from the smallest count,
// not in map order, so that the float result is the same on every run (a value
// right at a rule's threshold must not flip between runs).
func shannonEntropy(s string) float64 {
	if s == "" {
		return 0
	}
	counts := map[rune]int{}
	for _, r := range s {
		counts[r]++
	}
	ns := make([]int, 0, len(counts))
	for _, n := range counts {
		ns = append(ns, n)
	}
	slices.Sort(ns)
	inv := 1.0 / float64(len(s))
	var e float64
	for _, n := range ns {
		f := float64(n) * inv
		e -= f * math.Log2(f)
	}
	return e
}

// find is the first match of the rule in value at or after from, as byte
// offsets into value. A search that starts inside the value sees its start as
// the start of the text, so for a regex with an assertion that looks back (^,
// \b) a match that begins right at from, with nothing before its secret, is not
// believed: the search moves one rune on.
func (r *rule) find(value string, from int) []int {
	for from <= len(value) {
		loc := r.regex.FindStringSubmatchIndex(value[from:])
		if loc == nil {
			return nil
		}
		g := r.secretGroup
		if from > 0 && r.shape.ctxStart && loc[0] == 0 && loc[2*g] == 0 {
			from += nextRune(value[from:])
			continue
		}
		for i := range loc {
			if loc[i] >= 0 {
				loc[i] += from
			}
		}
		return loc
	}
	return nil
}
