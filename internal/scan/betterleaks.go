package scan

import (
	"errors"
	"fmt"
)

// betterleaksData and betterleaksBuilt are set by betterleaks_on.go (build tag
// betterleaks_default: the betterleaks default configuration is embedded) or
// betterleaks_off.go (no tag: nothing is embedded).

// loadBetterleaksRules returns the betterleaks default rule set that
// [extend] useBetterleaks = true adds. It is a variable so that the tests can
// stand in a small rule set.
var loadBetterleaksRules func() (*Config, error)

// Set in init, not in the declaration: parse reaches loadBetterleaksRules, and
// a declaration that refers back to parse would be an initialization cycle.
func init() {
	loadBetterleaksRules = func() (*Config, error) {
		if !betterleaksBuilt {
			return nil, errors.New("this build does not include the betterleaks default rules or the filter evaluator; build with -tags betterleaks_default")
		}
		return parseBetterleaks(betterleaksData)
	}
}

// parseBetterleaks reads the betterleaks default configuration (v2.0.3). It is
// read as the rule set of this program ([extend] is not allowed in it). The
// file-name paths of its rules are dropped (dropRulePaths, dropAllowlistPaths),
// and a rule that has only a path (pkcs12-file) is left out. The keys of
// betterleaks that this build does not implement yet (components, specificity,
// skipReport, valueGroup), and validate, analyze, revoke and confidence, are
// read and dropped here only. Its prefilter is ignored. Its filter expressions
// are compiled with the functions of the filter evaluator; tokenRatio is
// always false in this rule set.
func parseBetterleaks(data []byte) (*Config, error) {
	c, err := parseWith(data, parseOpts{noExtend: true, betterleaks: true})
	if err != nil {
		return nil, fmt.Errorf("betterleaks default rules: %w", err)
	}
	c.dropAllowlistPaths()
	c.dropRulePaths()
	return c, nil
}
