package scan

import (
	"embed"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// builtinFS holds the rule sets that come with the tool. They are gitleaks
// compatible TOML like any rule file, and are used by name through
// [extend] useBuiltin.
//
//go:embed builtin/*.toml
var builtinFS embed.FS

// builtinSets maps the name a rule file uses in useBuiltin to the embedded file.
var builtinSets = map[string]string{
	"pii":         "builtin/pii.toml",
	"pii-columns": "builtin/pii-columns.toml",
	"urls":        "builtin/urls.toml",
}

// BuiltinNames returns the names useBuiltin accepts, sorted.
func BuiltinNames() []string {
	names := make([]string, 0, len(builtinSets))
	for n := range builtinSets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// WithBuiltin returns a config of the built-in rule sets of names only, the same
// as a rule file that holds nothing but [extend] useBuiltin = names. It is the
// config of a scan that is given no rule file. No name is an error: a config
// without a rule would report that nothing was found.
func WithBuiltin(names ...string) (*Config, error) {
	if len(names) == 0 {
		return nil, errors.New("no built-in rule set named")
	}
	var b strings.Builder
	b.WriteString("[extend]\nuseBuiltin = [")
	for i, n := range names {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Quote(n))
	}
	b.WriteString("]\n")
	return Parse([]byte(b.String()))
}

// builtin parses the rule set of the name. The files are part of the program,
// so a file that does not parse is a bug that the tests catch.
func builtin(name string) (*Config, error) {
	data, err := builtinFS.ReadFile(builtinSets[name])
	if err != nil {
		return nil, err
	}
	c, err := parse(data, true)
	if err != nil {
		return nil, fmt.Errorf("built-in rule set %q: %w", name, err)
	}
	return c, nil
}

// applyExtend adds the rule sets that [extend] useDefault (the standard gitleaks
// rules), useBetterleaks (the betterleaks default rules) and useBuiltin name to
// c, and takes out the rules of disabledRules. In order of priority, low to
// high, they are: the standard rules, the betterleaks rules, the built-in ones
// in the order of useBuiltin and of each file, and the file's own rules. A rule
// replaces an earlier rule that has the same id and takes the stronger rule's
// position, so the file wins over the built-in sets, they win over betterleaks,
// and it wins over the standard rules. A name that is not a built-in rule set,
// and a disabled id that no rule has, are errors: a typo must not leave a rule
// on that the file meant to turn off.
func (p *parser) applyExtend(c *Config, ext extendDoc) {
	useDefault := ext.UseDefault != nil && *ext.UseDefault
	useBetterleaks := ext.UseBetterleaks != nil && *ext.UseBetterleaks
	if !useDefault && !useBetterleaks && len(ext.UseBuiltin) == 0 && len(ext.DisabledRules) == 0 {
		return
	}
	var std, better, builtinRules []*rule
	var omitted []string
	var global []*allowlist
	var betterFilters []*filterExpr
	if useDefault {
		d, err := loadDefaultRules()
		if err != nil {
			p.defaultFailed = true
			p.errorf("[extend] useDefault: %w", err)
		} else {
			std = slices.Clone(d.rules)
			omitted = append(omitted, d.omitted...)
			global = append(global, d.global...)
		}
	}
	if useBetterleaks {
		d, err := loadBetterleaksRules()
		if err != nil {
			p.defaultFailed = true
			p.errorf("[extend] useBetterleaks: %w", err)
		} else {
			better = slices.Clone(d.rules)
			omitted = append(omitted, d.omitted...)
			global = append(global, d.global...)
			betterFilters = append(betterFilters, d.filters...)
		}
	}
	seenSet := map[string]bool{}
	for _, name := range ext.UseBuiltin {
		if _, ok := builtinSets[name]; !ok {
			p.errorf("[extend] useBuiltin: unknown built-in rule set %q (known: %s)", name, strings.Join(BuiltinNames(), ", "))
			continue
		}
		if seenSet[name] {
			continue
		}
		seenSet[name] = true
		b, err := builtin(name)
		if err != nil {
			p.errs = append(p.errs, err)
			continue
		}
		builtinRules = append(builtinRules, b.rules...)
		global = append(global, b.global...)
	}
	own := map[string]bool{}
	for _, r := range c.rules {
		own[r.id] = true
	}
	betterIDs := map[string]bool{}
	for _, r := range better {
		betterIDs[r.id] = true
	}
	builtinIDs := map[string]bool{}
	for _, r := range builtinRules {
		builtinIDs[r.id] = true
	}
	// The rules of a weaker set stay only when no stronger set has their id.
	// A replacement keeps the stronger rule's position.
	std = slices.DeleteFunc(std, func(s *rule) bool {
		return betterIDs[s.id] || builtinIDs[s.id] || own[s.id]
	})
	better = slices.DeleteFunc(better, func(r *rule) bool {
		return builtinIDs[r.id] || own[r.id]
	})
	builtinRules = slices.DeleteFunc(builtinRules, func(r *rule) bool { return own[r.id] })
	rules := make([]*rule, 0, len(std)+len(better)+len(builtinRules)+len(c.rules))
	rules = append(rules, std...)
	rules = append(rules, better...)
	rules = append(rules, builtinRules...)
	rules = append(rules, c.rules...)
	known := map[string]bool{}
	for _, id := range omitted {
		known[id] = true
	}
	for _, r := range rules {
		known[r.id] = true
	}
	for _, id := range ext.DisabledRules {
		if !known[id] {
			p.errorf("[extend] disabledRules: no rule has the id %q", id)
		}
	}
	rules = slices.DeleteFunc(rules, func(r *rule) bool { return slices.Contains(ext.DisabledRules, r.id) })
	c.rules = rules
	c.global = append(global, c.global...)
	if len(betterFilters) > 0 {
		c.filters = append(betterFilters, c.filters...)
	}
}
