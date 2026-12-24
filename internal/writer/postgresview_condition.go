package writer

import (
	"fmt"
	"slices"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// PostgreSQL takes only a boolean as a condition, where MySQL takes any number.
// A column that is not boolean and is a condition by itself is refused, and one
// whose type is not known is output with a caution (design section 21.6). An
// expression used as a condition is not judged.

var (
	// pgConditionWords are followed by a condition.
	pgConditionWords = setOf("where", "having", "on", "not", "or", "xor")
	// pgOperandEnds and pgOperandStarts are what may stand next to a whole
	// operand of AND, OR and NOT. Any other word or operator there makes the
	// column a part of a larger expression.
	pgOperandStarts = setOf("(", ",", "where", "having", "on", "when", "then", "else", "and", "or", "xor", "not",
		"select", "distinct", "all")
	pgOperandEnds = setOf(")", ",", "and", "or", "xor", "when", "then", "else", "end", "as", "from", "where", "group",
		"having", "order", "limit", "union", "join", "inner", "left", "cross", "on")
)

// conditions judges the columns that are a condition by themselves.
func (m *pgMixed) conditions() {
	searched := m.searchedWhens()
	for i := 0; i < len(m.sig) && m.reason == ""; i++ {
		if !m.sig.ident(i) {
			continue
		}
		end := i + 1
		for m.sig.op(end, ".") && m.sig.ident(end+1) {
			end += 2
		}
		lo, hi := i, end
		i = end - 1
		// A view writes a column with its table; a name alone is an alias.
		if hi-lo < 3 {
			continue
		}
		col := m.cols[hi-1]
		// A generated column is refused wherever it is read (see checkBool).
		if col != nil && (col.Boolean || col.Generated) {
			continue
		}
		name := unquoteIdent(m.sig[hi-1].text)
		for m.sig.op(lo-1, "(") && m.sig.op(hi, ")") {
			lo, hi = lo-1, hi+1
		}
		if !m.isCondition(searched, lo, hi) {
			continue
		}
		if col != nil {
			m.reason = fmt.Sprintf("the column %s, which is not boolean, is used as a condition, which PostgreSQL does not allow",
				columnName(name, col.View))
			return
		}
		c := fmt.Sprintf("%sthe column %s is used as a condition and its type is not known", pgMayRefusePrefix, sqlvalue.QuoteIdent(name))
		if !slices.Contains(m.cautions, c) {
			m.cautions = append(m.cautions, c)
		}
	}
}

// isCondition reports whether the operand sig[lo:hi] is a condition by itself:
// the whole condition of WHERE and the like, an operand of AND, OR or NOT, or
// the first argument of IF().
func (m *pgMixed) isCondition(searched map[int]bool, lo, hi int) bool {
	before, after := m.sig.lower(lo-1), m.sig.lower(hi)
	if before == "(" && m.sig.lower(lo-2) == "if" && after == "," {
		return true
	}
	// The AND of a BETWEEN joins its bounds, not two conditions.
	logicalAnd := func(i int) bool { return m.sig.lower(i) == "and" && !isBetweenAnd(m.sig, i) }
	if before == "and" && !logicalAnd(lo-1) {
		return false
	}
	ends := hi == len(m.sig) || pgOperandEnds[after]
	if ends && (pgConditionWords[before] || before == "and" || searched[lo-1]) {
		return true
	}
	starts := lo == 0 || pgOperandStarts[before]
	return starts && (after == "or" || after == "xor" || logicalAnd(hi))
}

// lower returns the word or operator at i in lower case, "" for anything else.
func (s sigToks) lower(i int) string {
	t, ok := s.at(i)
	if !ok || t.kind != tokWord && t.kind != tokOp {
		return ""
	}
	return strings.ToLower(t.text)
}

// searchedWhens returns the indexes of the WHENs that are followed by a
// condition: those of CASE WHEN, not of CASE value WHEN.
func (m *pgMixed) searchedWhens() map[int]bool {
	out := map[int]bool{}
	var cases []bool // whether each open CASE is a searched one, innermost last
	for i := range m.sig {
		switch {
		case m.sig.word(i, "case"):
			cases = append(cases, m.sig.word(i+1, "when"))
		case m.sig.word(i, "end") && len(cases) > 0:
			cases = cases[:len(cases)-1]
		case m.sig.word(i, "when") && len(cases) > 0 && cases[len(cases)-1]:
			out[i] = true
		}
	}
	return out
}
