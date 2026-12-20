package scan

import (
	"regexp/syntax"
	"unicode/utf8"
)

// ruleShape is what a rule needs to know about its regex to resume a search at
// the end of a secret and to shorten a secret that failed its check. It is read
// from the parsed regex once, when the rule is loaded.
type ruleShape struct {
	// minDigits is the fewest digits the secret can hold: the digits that every
	// match of the secret group must have. A separator counts for none.
	minDigits int
	// ctxStart is set when the regex has an assertion that looks at the text
	// before the position (^, \b, \B). Such an assertion is read afresh at the
	// start of a resumed search, where it would see a start of text that is not.
	ctxStart bool
}

// shapeOf reads the regex of a rule. group is the secret group (0: the whole
// match). A regex that cannot be analysed gives the zero shape (no shortening
// below one digit is attempted by the caller when minDigits is 0, and the
// assertion is assumed absent).
func shapeOf(expr string, group int) ruleShape {
	re, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return ruleShape{}
	}
	var sh ruleShape
	sh.ctxStart = hasStartAssertion(re)
	target := re
	if group > 0 {
		if g := findGroup(re, group); g != nil {
			target = g
		}
	}
	sh.minDigits = minDigits(target)
	return sh
}

// hasStartAssertion reports whether a match can begin with an assertion that
// looks back (^, \b, \B). An assertion that only ends the match, as in
// (foo)\b, is not one: it never sees the text before the match.
func hasStartAssertion(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	case syntax.OpConcat:
		// An element that can match nothing lets the next one start the match.
		for _, s := range re.Sub {
			if hasStartAssertion(s) {
				return true
			}
			if !canBeEmpty(s) {
				return false
			}
		}
		return false
	}
	for _, s := range re.Sub {
		if hasStartAssertion(s) {
			return true
		}
	}
	return false
}

// canBeEmpty reports whether re can match the empty string (conservatively
// true for anything it does not know).
func canBeEmpty(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpLiteral, syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return false
	case syntax.OpPlus, syntax.OpCapture:
		return canBeEmpty(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min == 0 || canBeEmpty(re.Sub[0])
	case syntax.OpConcat:
		for _, s := range re.Sub {
			if !canBeEmpty(s) {
				return false
			}
		}
		return true
	case syntax.OpAlternate:
		for _, s := range re.Sub {
			if canBeEmpty(s) {
				return true
			}
		}
		return false
	}
	return true
}

func findGroup(re *syntax.Regexp, n int) *syntax.Regexp {
	if re.Op == syntax.OpCapture && re.Cap == n {
		return re
	}
	for _, s := range re.Sub {
		if g := findGroup(s, n); g != nil {
			return g
		}
	}
	return nil
}

// minDigits is the fewest digits that a match of re holds.
func minDigits(re *syntax.Regexp) int {
	switch re.Op {
	case syntax.OpLiteral:
		n := 0
		for _, r := range re.Rune {
			if r >= '0' && r <= '9' {
				n++
			}
		}
		return n
	case syntax.OpCharClass:
		// A class that holds only digits is one digit; any other class may be a
		// separator, which counts for none.
		for i := 0; i+1 < len(re.Rune); i += 2 {
			if re.Rune[i] < '0' || re.Rune[i+1] > '9' {
				return 0
			}
		}
		if len(re.Rune) == 0 {
			return 0
		}
		return 1
	case syntax.OpCapture, syntax.OpPlus:
		return minDigits(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min * minDigits(re.Sub[0])
	case syntax.OpConcat:
		n := 0
		for _, s := range re.Sub {
			n += minDigits(s)
		}
		return n
	case syntax.OpAlternate:
		n := -1
		for _, s := range re.Sub {
			if m := minDigits(s); n < 0 || m < n {
				n = m
			}
		}
		return max(n, 0)
	}
	return 0
}

// shorten looks for the longest prefix of value[start:end] that check accepts,
// for a secret that check refused as a whole. Candidates lose one byte at a time
// from the end, in that fixed order. A candidate that ends in a separator is
// skipped (the one before it, ending in a digit, is tried next), one that holds
// fewer digits than minDigits ends the search, and one that is followed by a
// digit is skipped, since it would be a piece of a longer run of digits. It
// returns the end of the first candidate that passes, or -1.
func shorten(value string, start, end, minDigits int, check func(string) bool) int {
	if minDigits <= 0 {
		return -1
	}
	digits := 0
	for i := start; i < end; i++ {
		if isDigit(value[i]) {
			digits++
		}
	}
	for e := end - 1; e > start && digits >= minDigits; e-- {
		if !isDigit(value[e]) {
			continue
		}
		// value[e] is the digit that this candidate drops, so it is the digit
		// that follows it.
		digits--
		if digits < minDigits {
			return -1
		}
		// The candidate ends before value[e]; trim the separators it ends in.
		ce := e
		for ce > start && !isDigit(value[ce-1]) {
			ce--
		}
		if ce <= start {
			return -1
		}
		if isDigit(value[ce]) {
			continue
		}
		if check(value[start:ce]) {
			return ce
		}
	}
	return -1
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// nextRune is the byte length of the rune at the start of s (1 for an empty s).
func nextRune(s string) int {
	if s == "" {
		return 1
	}
	_, n := utf8.DecodeRuneInString(s)
	return n
}
