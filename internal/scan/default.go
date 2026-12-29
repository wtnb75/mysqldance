package scan

import (
	"errors"
	"fmt"
	"slices"
)

// defaultRulesBuilt and defaultRulesData are set by default_on.go (build tag
// gitleaks_default: the standard gitleaks.toml is embedded) or default_off.go
// (no tag: nothing is embedded).

// loadDefaultRules returns the standard rule set that [extend] useDefault = true
// adds. It is a variable so that the tests can stand in a small rule set.
var loadDefaultRules func() (*Config, error)

// Set in init, not in the declaration: parse reaches loadDefaultRules, and a
// declaration that refers back to parse would be an initialization cycle.
func init() {
	loadDefaultRules = func() (*Config, error) {
		if !defaultRulesBuilt {
			return nil, errors.New("this build does not include the standard gitleaks rules; build with -tags gitleaks_default (task build does)")
		}
		return parseDefault(defaultRulesData)
	}
}

// parseDefault reads the standard gitleaks.toml. It is read as the rule set of
// this program ([extend] is not allowed in it). The file names in it are
// dropped (dropAllowlistPaths, dropRulePaths), and its global allowlists are
// given to its own rules only (see below). A key that this build does not read
// is an error that names it, as in any rule file, so that a new version of the
// file cannot silently weaken a rule.
func parseDefault(data []byte) (*Config, error) {
	c, err := parse(data, true)
	if err != nil {
		return nil, fmt.Errorf("standard gitleaks rules: %w", err)
	}
	c.dropAllowlistPaths()
	c.dropRulePaths()
	// The standard global allowlist is written for the standard rules (one of
	// its regexes, `(?i)^true|false|null$`, matches any secret that holds
	// "false"). As a global allowlist of the merged config it would also hide
	// the findings of the built-in rules and of the file's own rules, so each
	// standard rule carries it instead.
	for _, r := range c.rules {
		r.allow = append(r.allow, c.global...)
	}
	c.global = nil
	return c, nil
}

// dropRulePaths removes the file-name path of an imported rule set (the
// standard gitleaks rules and the betterleaks default rules). Matched against
// DB.TABLE.COLUMN, a path such as `\.php$` would keep the rule from ever
// firing, so the regex of the rule is applied to every column instead (more
// findings, not fewer). A rule that has only a path (it flags a file by its
// name, e.g. a .p12 file) has nothing left to look for in a value, and is
// dropped; its id is remembered so that disabledRules may still name it.
func (c *Config) dropRulePaths() {
	c.rules = slices.DeleteFunc(c.rules, func(r *rule) bool {
		pathOnly := r.regex == nil && r.path != nil
		if pathOnly {
			c.omitted = append(c.omitted, r.id)
		}
		return pathOnly
	})
	for _, r := range c.rules {
		r.path = nil
	}
	c.buildIndex()
}

// dropAllowlistPaths removes the file-oriented paths from the allowlists of an
// imported rule set (spec 20.2, B-206). A path of gitleaks is matched against a
// file name, but here it would be matched against DB.TABLE.COLUMN, and a regex
// for ".bin" or "go.sum" would exempt columns of such names from every rule.
// An allowlist whose condition is OR loses only its paths (and goes if nothing
// else is left); one whose condition is AND goes whole, since without its paths
// it would allow more than it did. Either way fewer findings are allowed.
func (c *Config) dropAllowlistPaths() {
	c.global = withoutPaths(c.global)
	for _, r := range c.rules {
		r.allow = withoutPaths(r.allow)
	}
}

func withoutPaths(list []*allowlist) []*allowlist {
	var out []*allowlist
	for _, a := range list {
		if len(a.paths) > 0 {
			if a.and {
				continue
			}
			a.paths = nil
			if len(a.regexes) == 0 && len(a.stopwords) == 0 {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}
