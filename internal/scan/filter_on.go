//go:build betterleaks_default

package scan

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"strings"
	"sync"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
)

// filterExpr is a compiled filter expression. A filter that evaluates to true
// drops the finding it was evaluated on. It is compiled when the config is read;
// an evaluation error is reported as a warning and the finding is kept.
type filterExpr struct {
	program  *vm.Program
	imported bool // a rule of the betterleaks default set (tokenRatio is bound)
}

// filterBuiltins are the Expr built-ins that a filter expression may use.
// Every other built-in, including now(), date(), env and toJSON, is disabled
// so that a filter is a pure function of the finding and the (empty)
// attributes.
var filterBuiltins = []string{
	"len", "split", "max", "min", "replace",
	"fromBase64", "join", "lower", "repeat", "map",
}

var filterPlaceholderFinding = map[string]any{
	"secret":               "",
	"captures":             map[string]string{},
	"match":                "",
	"line":                 "",
	"rule_id":              "",
	"description":          "",
	"confidence":           "",
	"context":              "",
	"entropy":              "",
	"fragment_raw":         "",
	"match_start_idx":      0,
	"match_end_idx":        0,
	"match_line_start_idx": 0,
	"match_line_end_idx":   0,
}

var filterBaseEnv = map[string]any{
	"entropy":       filterEntropy,
	"matchesAny":    filterMatchesAny,
	"findMatch":     filterFindMatch,
	"containsAny":   filterContainsAny,
	"startsWithAny": filterStartsWithAny,
	"setConfidence": filterSetConfidence,
}

// compileFilter compiles an Expr filter expression. imported is true for a rule
// of the betterleaks default set: there tokenRatio is bound and returns 0
// (always false in the conditions of the rules). In a file of the user,
// tokenRatio is not bound, so using it is a compile error.
func compileFilter(code string, imported bool) (*filterExpr, error) {
	env := maps.Clone(filterBaseEnv)
	env["finding"] = filterPlaceholderFinding
	env["attributes"] = map[string]string{}
	if imported {
		env["tokenRatio"] = filterTokenRatio
	}
	opts := []expr.Option{
		expr.Env(env),
		expr.AsBool(),
		expr.DisableAllBuiltins(),
	}
	for _, name := range filterBuiltins {
		opts = append(opts, expr.EnableBuiltin(name))
	}
	program, err := expr.Compile(code, opts...)
	if err != nil {
		return nil, err
	}
	return &filterExpr{program: program, imported: imported}, nil
}

// skip evaluates the filter on one finding. An error means the expression
// could not be evaluated; the caller warns and keeps the finding.
func (f *filterExpr) skip(finding map[string]any) (bool, error) {
	env := maps.Clone(filterBaseEnv)
	env["finding"] = finding
	env["attributes"] = map[string]string{}
	if f.imported {
		env["tokenRatio"] = filterTokenRatio
	}
	out, err := expr.Run(f.program, env)
	if err != nil {
		return false, err
	}
	skip, ok := out.(bool)
	if !ok {
		return false, fmt.Errorf("filter returned %T, not bool", out)
	}
	return skip, nil
}

// filterEntropy is the Shannon entropy of the bytes of s, as betterleaks
// computes it (not the rune-based one of a rule's entropy key).
func filterEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var freq [256]float64
	for i := 0; i < len(s); i++ {
		freq[s[i]]++
	}
	n := float64(len(s))
	var h float64
	for _, f := range freq {
		if f > 0 {
			p := f / n
			h -= p * math.Log2(p)
		}
	}
	return h
}

func filterTokenRatio(string) float64 { return 0 }

func filterSetConfidence(value string) (string, error) {
	switch value {
	case "low", "medium", "high":
		return value, nil
	}
	return "", fmt.Errorf("setConfidence: invalid confidence %q (expected low, medium, or high)", value)
}

type compiledPatterns struct {
	re  *regexp.Regexp
	err error
}

var patternCache sync.Map // joined pattern list -> compiledPatterns

func compileJoinedRegex(patterns []string) (*regexp.Regexp, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	key := strings.Join(patterns, "\x00")
	if v, ok := patternCache.Load(key); ok {
		cp := v.(compiledPatterns)
		return cp.re, cp.err
	}
	parts := make([]string, len(patterns))
	for i, p := range patterns {
		parts[i] = "(?:" + p + ")"
	}
	re, err := regexp.Compile(strings.Join(parts, "|"))
	patternCache.Store(key, compiledPatterns{re: re, err: err})
	return re, err
}

func filterMatchesAny(values, patterns any) (bool, error) {
	re, err := compileJoinedRegex(toStringSlice(patterns))
	if err != nil || re == nil {
		return false, err
	}
	return anyString(values, re.MatchString), nil
}

func filterFindMatch(s, pattern string) (string, error) {
	re, err := compileJoinedRegex([]string{pattern})
	if err != nil || re == nil {
		return "", err
	}
	return re.FindString(s), nil
}

func filterContainsAny(values, terms any) bool {
	ts := toStringSlice(terms)
	if len(ts) == 0 {
		return false
	}
	lowered := make([]string, len(ts))
	for i, t := range ts {
		lowered[i] = strings.ToLower(t)
	}
	return anyString(values, func(value string) bool {
		lower := strings.ToLower(value)
		for _, t := range lowered {
			if strings.Contains(lower, t) {
				return true
			}
		}
		return false
	})
}

func filterStartsWithAny(values, prefixes any) bool {
	ps := toStringSlice(prefixes)
	if len(ps) == 0 {
		return false
	}
	return anyString(values, func(value string) bool {
		for _, p := range ps {
			if strings.HasPrefix(value, p) {
				return true
			}
		}
		return false
	})
}

// anyString applies match to a string or to every string in a list. A list
// with a non-string item gives false, as in betterleaks.
func anyString(value any, match func(string) bool) bool {
	switch v := value.(type) {
	case string:
		return match(v)
	case []string:
		for _, s := range v {
			if match(s) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		for _, item := range v {
			if match(item.(string)) {
				return true
			}
		}
	}
	return false
}

func toStringSlice(v any) []string {
	switch ss := v.(type) {
	case []string:
		return ss
	case []any:
		out := make([]string, 0, len(ss))
		for _, item := range ss {
			s, ok := item.(string)
			if !ok {
				return nil
			}
			out = append(out, s)
		}
		return out
	default:
		return nil
	}
}
