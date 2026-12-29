package writer

import (
	"fmt"
	"slices"
	"strings"
)

// PostgreSQL does not mix boolean and integer in the branches of a CASE, at one
// position of a UNION or on the two sides of a comparison (design section 21.4).
// The left side of a simple CASE, IN and BETWEEN is compared with each WHEN
// value, element or bound, so those are judged one pair at a time.
// A boolean column next to a number is refused; next to anything whose type is
// not known, the view is output with a caution. The mix is judged only with a
// boolean column whose table is known (see resolvePGColumns); a column used as a
// condition is judged apart (see conditions). A COALESCE, IFNULL or NULLIF of
// boolean operands and an IN or BETWEEN predicate on boolean operands are
// boolean too (B-289), and a boolean column on the left of IN or BETWEEN is
// checked here as well.

// pgMayRefusePrefix starts a caution about a view that PostgreSQL may refuse;
// writeViews reports it apart from the results that differ.
const pgMayRefusePrefix = "PostgreSQL may refuse: "

type pgOperandClass int

const (
	pgAnyType pgOperandClass = iota // NULL, TRUE, FALSE: they fit a boolean
	pgBoolean                       // a boolean column
	pgNumber                        // a number, or a column that is not boolean
	pgUnknown                       // an expression, or a column of an unknown table
)

type pgOperand struct {
	class pgOperandClass
	kind  pgTypeClass
	name  string // how a warning names a boolean column or a number
	// column is true for a column whose table or view is known and that is not
	// generated: it tells a column that is not boolean from a number literal.
	column bool
	str    bool // a string literal: its type is unknown, but it adapts
}

type pgMixed struct {
	sig sigToks
	// cols[i] is the column whose name is sig[i], or nil when it is not known.
	cols     []*pgColumn
	env      *pgViewEnv
	reason   string
	cautions []string
}

// checkPGMixed returns why the view is not output, or what PostgreSQL may
// refuse in it.
func checkPGMixed(toks []viewTok, resolved map[*viewTok]pgColumn, env *pgViewEnv) (reason string, cautions []string) {
	m := newPGMixed(toks, resolved, env)
	for i := 0; i < len(m.sig) && m.reason == ""; i++ {
		switch {
		case m.sig.word(i, "case"):
			results, subject, values := m.caseOperands(i)
			m.judge("used in a CASE branch with", results)
			m.judgePairs(subject, values)
		case m.sig.word(i, "in") && m.sig.op(i+1, "("):
			left := m.predicateLeft(i)
			if left.class == pgBoolean {
				if r := m.checkBooleanIn(i, left); r != "" {
					m.reason = r
				} else if end := matchingParen(m.sig, i+1); end >= 0 {
					m.reason = m.checkBooleanResultUse(m.predicateStart(i), end+1, boolRefusalSubject(pgOperand{name: "IN"}))
				}
				continue
			}
			m.judgePairs(left, m.inElements(i))
		case m.sig.word(i, "between"):
			if and := m.betweenAnd(i); and >= 0 {
				left := m.predicateLeft(i)
				bound := []pgOperand{m.operand(i+1, and), m.right(and)}
				if left.class == pgBoolean {
					if r := m.checkBooleanBetween(left, bound); r != "" {
						m.reason = r
					} else {
						m.reason = m.checkBooleanResultUse(m.predicateStart(i), m.operandEnd(and+1),
							boolRefusalSubject(pgOperand{name: "BETWEEN"}))
					}
					continue
				}
				m.judgePairs(left, bound)
			}
		case m.sig.word(i, "if") && m.sig.op(i+1, "("):
			// IF() is written as a CASE.
			if end := matchingParen(m.sig, i+1); end >= 0 {
				if args := m.split(i+2, end); len(args) == 3 {
					m.judge("used in a CASE branch with", []pgOperand{m.operand(args[1][0], args[1][1]), m.operand(args[2][0], args[2][1])})
				}
			}
		case m.sig.opIn(i, compareOps):
			m.judge("compared with", []pgOperand{m.left(i), m.right(i)})
		}
	}
	if m.reason == "" {
		m.booleanCalls()
	}
	if m.reason == "" {
		m.union()
	}
	if m.reason == "" {
		m.conditions()
	}
	if m.reason != "" {
		return m.reason, nil
	}
	return "", m.cautions
}

func newPGMixed(toks []viewTok, resolved map[*viewTok]pgColumn, env *pgViewEnv) *pgMixed {
	sig, at := sigIndex(toks)
	m := &pgMixed{sig: sig, cols: make([]*pgColumn, len(sig)), env: env}
	for i, j := range at {
		if c, ok := resolved[&toks[j]]; ok {
			m.cols[i] = &c
		}
	}
	return m
}

// boolRefusalSubject names a boolean operand in a refusal. A column says that
// TINYINT(1) becomes boolean; an expression names its call.
func boolRefusalSubject(o pgOperand) string {
	if o.column {
		return "the boolean column " + o.name + " (TINYINT(1) becomes boolean)"
	}
	return "the boolean expression " + o.name
}

func boolCautionSubject(o pgOperand) string {
	if o.column {
		return "the boolean column " + o.name
	}
	return "the boolean expression " + o.name
}

// isKnownBooleanArg reports whether an operand of COALESCE, IFNULL, NULLIF or
// of the left side of IN and BETWEEN is known to be boolean: TRUE, FALSE, NULL
// or a boolean column. A call or another expression is not seen through.
func isKnownBooleanArg(o pgOperand) bool {
	return o.class == pgAnyType || o.class == pgBoolean && o.column
}

func isStrongBoolean(o pgOperand) bool {
	return o.class == pgBoolean || o.class == pgAnyType && o.kind == pgTypeBoolean
}

// pgCallName returns the name a COALESCE, IFNULL or NULLIF call is reported
// with, and false for any other word.
func pgCallName(word string) (string, bool) {
	switch strings.ToLower(word) {
	case "coalesce":
		return "COALESCE", true
	case "ifnull":
		return "COALESCE", true
	case "nullif":
		return "NULLIF", true
	}
	return "", false
}

// callArgs returns the name and argument ranges of the COALESCE, IFNULL or
// NULLIF call that spans sig[lo:hi].
func (m *pgMixed) callArgs(lo, hi int) (name string, args [][2]int, ok bool) {
	if lo < 0 || hi > len(m.sig) || lo+1 >= hi || m.sig[lo].kind != tokWord {
		return "", nil, false
	}
	name, isCall := pgCallName(m.sig[lo].text)
	if !isCall || !m.sig.op(lo+1, "(") || matchingParen(m.sig, lo+1) != hi-1 {
		return "", nil, false
	}
	args = m.split(lo+2, hi-1)
	switch strings.ToLower(m.sig[lo].text) {
	case "ifnull", "nullif":
		if len(args) != 2 {
			return "", nil, false
		}
	case "coalesce":
		if len(args) < 1 {
			return "", nil, false
		}
	}
	return name, args, true
}

// booleanCallOperand returns the boolean value of a COALESCE, IFNULL or NULLIF
// call whose arguments are all known boolean and include a boolean (B-289).
func (m *pgMixed) booleanCallOperand(lo, hi int) (pgOperand, bool) {
	name, args, ok := m.callArgs(lo, hi)
	if !ok {
		return pgOperand{}, false
	}
	strong := false
	for _, r := range args {
		o := m.operand(r[0], r[1])
		if !isKnownBooleanArg(o) {
			return pgOperand{}, false
		}
		if isStrongBoolean(o) {
			strong = true
		}
	}
	if !strong {
		return pgOperand{}, false
	}
	return pgOperand{class: pgBoolean, name: name + "()", kind: pgTypeBoolean}, true
}

// booleanPredicateOperand returns the boolean value of an IN or BETWEEN
// predicate whose operands are all known boolean (B-289). A predicate that is
// refused elsewhere is not classified here.
func (m *pgMixed) booleanPredicateOperand(lo, hi int) (pgOperand, bool) {
	part := m.sig[lo:hi]
	for _, rel := range depth0(part, func(i int) bool {
		return isWord(part[i], "in") || isWord(part[i], "between")
	}) {
		k := lo + rel
		if k <= lo {
			continue
		}
		leftEnd := k
		if m.sig.word(leftEnd-1, "not") {
			leftEnd--
		}
		if leftEnd <= lo {
			continue
		}
		left := m.operand(lo, leftEnd)
		if left.class != pgBoolean {
			continue
		}
		if m.sig.word(k, "in") {
			if !m.sig.op(k+1, "(") || matchingParen(m.sig, k+1) != hi-1 || m.checkBooleanIn(k, left) != "" {
				continue
			}
			return pgOperand{class: pgBoolean, name: "IN", kind: pgTypeBoolean}, true
		}
		and := m.betweenAnd(k)
		if and < 0 || and >= hi {
			continue
		}
		if !isKnownBooleanArg(m.operand(k+1, and)) || !isKnownBooleanArg(m.operand(and+1, hi)) {
			continue
		}
		return pgOperand{class: pgBoolean, name: "BETWEEN", kind: pgTypeBoolean}, true
	}
	return pgOperand{}, false
}

// predicateStart returns the start of the left operand of the IN or BETWEEN
// at sig[at], including the optional NOT before it.
func (m *pgMixed) predicateStart(at int) int {
	end := at
	if m.sig.word(end-1, "not") {
		end--
	}
	return m.operandStart(end)
}

// operandStart returns where the single operand that ends before sig[end]
// starts: a column, a call, or something in parentheses.
func (m *pgMixed) operandStart(end int) int {
	if end <= 0 {
		return 0
	}
	j := end - 1
	switch {
	case m.sig.op(j, ")"):
		open := openingParen(m.sig, j)
		if open < 0 {
			return j
		}
		if w, ok := m.sig.at(open - 1); ok && w.kind == tokWord && !viewKeywords[strings.ToLower(w.text)] {
			return open - 1
		}
		return open
	case m.sig.ident(j):
		for j >= 2 && m.sig.op(j-1, ".") && m.sig.ident(j-2) {
			j -= 2
		}
		return j
	}
	return j
}

// operandEnd returns the index after the single operand starting at sig[i].
func (m *pgMixed) operandEnd(i int) int {
	t, ok := m.sig.at(i)
	if !ok {
		return i
	}
	switch {
	case m.sig.op(i, "("):
		if end := matchingParen(m.sig, i); end >= 0 {
			return end + 1
		}
	case t.kind == tokWord && m.sig.op(i+1, "("):
		if end := matchingParen(m.sig, i+1); end >= 0 {
			return end + 1
		}
	case t.kind == tokIdent:
		end := i + 1
		for m.sig.op(end, ".") && m.sig.ident(end+1) {
			end += 2
		}
		return end
	}
	return i + 1
}

// judge refuses a boolean column among ops that also hold a number, and
// cautions one among ops that hold an unknown type.
func (m *pgMixed) judge(how string, ops []pgOperand) {
	find := func(class pgOperandClass) int {
		return slices.IndexFunc(ops, func(o pgOperand) bool { return o.class == class })
	}
	b := find(pgBoolean)
	if b < 0 || m.reason != "" {
		return
	}
	if n := find(pgNumber); n >= 0 {
		m.reason = fmt.Sprintf("%s is %s %s, which PostgreSQL does not allow",
			boolRefusalSubject(ops[b]), how, ops[n].name)
		return
	}
	if find(pgUnknown) >= 0 {
		c := fmt.Sprintf("%s%s is %s a value whose type is not known", pgMayRefusePrefix, boolCautionSubject(ops[b]), how)
		if !slices.Contains(m.cautions, c) {
			m.cautions = append(m.cautions, c)
		}
	}
}

// operand classifies sig[lo:hi].
func (m *pgMixed) operand(lo, hi int) pgOperand {
	for hi-lo >= 2 && m.sig.op(lo, "(") && matchingParen(m.sig, lo) == hi-1 {
		lo, hi = lo+1, hi-1
	}
	unknown := pgOperand{class: pgUnknown}
	if lo < 0 || hi > len(m.sig) || lo >= hi {
		return unknown
	}
	t := m.sig[lo]
	switch {
	case hi-lo == 1 && t.kind == tokNumber:
		return pgOperand{class: pgNumber, name: "a number", kind: pgNumberKind(t.text)}
	case hi-lo == 1 && t.kind == tokString:
		return pgOperand{class: pgUnknown, str: true}
	case hi-lo == 1 && isWord(t, "null"):
		return pgOperand{class: pgAnyType, name: "NULL", kind: pgTypeAny}
	case hi-lo == 1 && (isWord(t, "true") || isWord(t, "false")):
		return pgOperand{class: pgAnyType, name: strings.ToUpper(t.text), kind: pgTypeBoolean}
	case m.sig.op(lo, "-", "+"):
		// A signed number; a negated expression is not judged.
		if o := m.operand(lo+1, hi); o.class == pgNumber && o.name == "a number" {
			return o
		}
	case m.sig[lo].kind == tokWord && m.sig.op(lo+1, "("):
		if o, ok := m.booleanCallOperand(lo, hi); ok {
			return o
		}
	case isColumn(m.sig[lo:hi]):
		col := m.cols[hi-1]
		if col == nil || col.Generated {
			return unknown
		}
		name := columnName(unquoteIdent(m.sig[hi-1].text), col.View)
		if col.Boolean {
			return pgOperand{class: pgBoolean, name: name, column: true, kind: pgTypeBoolean}
		}
		return pgOperand{class: pgNumber, name: "the column " + name + ", which is not boolean", column: true, kind: col.Kind}
	}
	if o, ok := m.booleanPredicateOperand(lo, hi); ok {
		return o
	}
	return unknown
}

// left is the operand before the comparison at sig[op].
func (m *pgMixed) left(op int) pgOperand {
	start := op - 1
	switch {
	case m.sig.op(start, ")"):
		start = openingParen(m.sig, start)
		// A word before the parenthesis that is no keyword is a function.
		if w, ok := m.sig.at(start - 1); ok && w.kind == tokWord && !viewKeywords[strings.ToLower(w.text)] {
			return m.operand(start-1, op)
		}
	case m.sig.ident(start):
		for m.sig.op(start-1, ".") && m.sig.ident(start-2) {
			start -= 2
		}
	}
	// PostgreSQL reads "a IN (1) = b" as one predicate on the left.
	if m.sig.word(start-1, "in") || m.sig.word(start-1, "like") {
		return pgOperand{class: pgUnknown}
	}
	if m.sig.opIn(start-1, numericOps) {
		// A sign has no operand before it.
		before, ok := m.sig.at(start - 2)
		sign := m.sig.op(start-1, "-", "+") && (!ok || before.kind == tokOp && before.text != ")" ||
			before.kind == tokWord && viewKeywords[strings.ToLower(before.text)] && !isWord(before, "end"))
		if !sign {
			return pgOperand{class: pgUnknown}
		}
		start--
	}
	return m.operand(start, op)
}

// right is the operand after the comparison at sig[op].
func (m *pgMixed) right(op int) pgOperand {
	i := op + 1
	for m.sig.op(i, "-", "+") {
		i++
	}
	t, ok := m.sig.at(i)
	end := i + 1
	switch {
	case !ok || t.kind == tokWord && isWord(t, "case"):
		return pgOperand{class: pgUnknown}
	case m.sig.op(i, "("):
		end = matchingParen(m.sig, i) + 1
	case t.kind == tokWord && m.sig.op(i+1, "("):
		end = matchingParen(m.sig, i+1) + 1
	case t.kind == tokIdent:
		for m.sig.op(end, ".") && m.sig.ident(end+1) {
			end += 2
		}
	}
	if end <= i {
		return pgOperand{class: pgUnknown}
	}
	// IN, BETWEEN, LIKE and NOT bind tighter than the comparison.
	if m.sig.opIn(end, numericOps) || m.sig.word(end, "in") || m.sig.word(end, "between") ||
		m.sig.word(end, "like") || m.sig.word(end, "not") {
		return pgOperand{class: pgUnknown}
	}
	return m.operand(op+1, end)
}

// judgePairs judges left with each of others on its own: judged all together,
// NULL IN (flag, 1) would be refused for the boolean column and the number,
// which PostgreSQL never compares with each other.
func (m *pgMixed) judgePairs(left pgOperand, others []pgOperand) {
	for _, o := range others {
		m.judge("compared with", []pgOperand{left, o})
	}
}

// caseOperands returns the results (THEN and ELSE) of the CASE at sig[at] and,
// for CASE value WHEN, the value and what each WHEN compares it with.
func (m *pgMixed) caseOperands(at int) (results []pgOperand, subject pgOperand, values []pgOperand) {
	simple := !m.sig.word(at+1, "when")
	start, when, parens, nested := -1, -1, 0, 0
	for i := at + 1; i < len(m.sig); i++ {
		switch {
		case m.sig.op(i, "("):
			parens++
		case m.sig.op(i, ")"):
			parens--
		case parens > 0:
		case m.sig.word(i, "case"):
			nested++
		case nested > 0:
			if m.sig.word(i, "end") {
				nested--
			}
		case m.sig.word(i, "when") || m.sig.word(i, "then") || m.sig.word(i, "else") || m.sig.word(i, "end"):
			if start >= 0 {
				results = append(results, m.operand(start, i))
				start = -1
			}
			switch {
			case m.sig.word(i, "when") && simple:
				if when < 0 {
					subject = m.operand(at+1, i)
				}
				when = i + 1
			case m.sig.word(i, "then"):
				if simple && when >= 0 {
					values = append(values, m.operand(when, i))
				}
				start = i + 1
			case m.sig.word(i, "else"):
				start = i + 1
			case m.sig.word(i, "end"):
				return results, subject, values
			}
		}
	}
	return results, subject, values
}

// predicateLeft is the operand before the IN or BETWEEN at sig[at], or before
// its NOT.
func (m *pgMixed) predicateLeft(at int) pgOperand {
	if m.sig.word(at-1, "not") {
		at--
	}
	return m.left(at)
}

// inElements returns the elements of the list of the IN at sig[at]. A subquery
// is one value of an unknown type: its commas separate no elements.
func (m *pgMixed) inElements(at int) []pgOperand {
	end := matchingParen(m.sig, at+1)
	if end < 0 || m.sig.word(at+2, "select") {
		return []pgOperand{{class: pgUnknown}}
	}
	var out []pgOperand
	for _, r := range m.split(at+2, end) {
		out = append(out, m.operand(r[0], r[1]))
	}
	return out
}

// betweenAnd returns the index of the AND that joins the bounds of the BETWEEN
// at sig[at], or -1. The lower bound may be a CASE without parentheses
// (MariaDB), whose AND is skipped.
func (m *pgMixed) betweenAnd(at int) int {
	parens, cases := 0, 0
	for i := at + 1; i < len(m.sig) && parens >= 0; i++ {
		switch {
		case m.sig.op(i, "("):
			parens++
		case m.sig.op(i, ")"):
			parens--
		case parens > 0:
		case m.sig.word(i, "case"):
			cases++
		case m.sig.word(i, "end"):
			cases--
		case cases == 0 && m.sig.word(i, "and"):
			return i
		}
	}
	return -1
}

// split returns the ranges of sig[lo:hi] between the commas of depth 0.
func (m *pgMixed) split(lo, hi int) [][2]int {
	var out [][2]int
	part := m.sig[lo:hi]
	start := lo
	for _, i := range depth0(part, func(i int) bool { return part.op(i, ",") }) {
		out = append(out, [2]int{start, lo + i})
		start = lo + i + 1
	}
	return append(out, [2]int{start, hi})
}

// checkBooleanIn judges a boolean value on the left of IN: every element must
// be known boolean, or the subquery must select one resolved boolean column.
func (m *pgMixed) checkBooleanIn(at int, left pgOperand) string {
	end := matchingParen(m.sig, at+1)
	if end < 0 {
		return ""
	}
	inner := m.sig[at+2 : end]
	if isSubquery(inner) {
		if m.subqueryIsBooleanColumn(inner) {
			return ""
		}
		return boolRefusalSubject(left) + " is used with IN or BETWEEN, whose subquery does not select a boolean column"
	}
	for _, r := range m.split(at+2, end) {
		if !isKnownBooleanArg(m.operand(r[0], r[1])) {
			return boolRefusalSubject(left) + " is used with IN or BETWEEN, whose other operands are not all boolean"
		}
	}
	return ""
}

func (m *pgMixed) checkBooleanBetween(left pgOperand, bounds []pgOperand) string {
	for _, o := range bounds {
		if !isKnownBooleanArg(o) {
			return boolRefusalSubject(left) + " is used with IN or BETWEEN, whose other operands are not all boolean"
		}
	}
	return ""
}

// subqueryIsBooleanColumn reports whether the subquery inner selects exactly
// one resolved boolean column and has no UNION.
func (m *pgMixed) subqueryIsBooleanColumn(inner sigToks) bool {
	if len(inner) == 0 || !isWord(inner[0], "select") {
		return false
	}
	if slices.ContainsFunc(inner, func(t viewTok) bool { return isWord(t, "union") }) {
		return false
	}
	froms := depth0(inner, func(i int) bool { return isWord(inner[i], "from") })
	if len(froms) == 0 {
		return false
	}
	tables := pgFromTables(inner)
	if tables == nil || m.env == nil {
		return false
	}
	lo := 1
	for lo < froms[0] && (isWord(inner[lo], "all") || isWord(inner[lo], "distinct")) {
		lo++
	}
	items := splitTop(inner[lo:froms[0]])
	if len(items) != 1 {
		return false
	}
	item := items[0]
	if n := len(item); n >= 2 && isWord(item[n-2], "as") {
		item = item[:n-2]
	}
	if len(item) != 3 || !isColumn(item) {
		return false
	}
	table := tables[unquoteIdent(item[0].text)]
	if table == "" {
		return false
	}
	columns, ok := m.env.Tables[table]
	if !ok {
		columns = m.env.Views[table]
	}
	col, ok := columns[unquoteIdent(item[2].text)]
	return ok && col.Boolean
}

// booleanCalls refuses a COALESCE, IFNULL or NULLIF call that mixes a boolean
// with something else, and refuses the result of a boolean call used as a
// number (B-289).
func (m *pgMixed) booleanCalls() {
	for i := 0; i < len(m.sig) && m.reason == ""; i++ {
		if m.sig[i].kind != tokWord {
			continue
		}
		if _, isCall := pgCallName(m.sig[i].text); !isCall || !m.sig.op(i+1, "(") {
			continue
		}
		end := matchingParen(m.sig, i+1)
		if end < 0 {
			continue
		}
		name, args, ok := m.callArgs(i, end+1)
		if !ok {
			continue
		}
		ops := make([]pgOperand, 0, len(args))
		allKnown, strong := true, false
		for _, r := range args {
			o := m.operand(r[0], r[1])
			ops = append(ops, o)
			if isStrongBoolean(o) {
				strong = true
			}
			if !isKnownBooleanArg(o) {
				allKnown = false
			}
		}
		if !strong {
			continue
		}
		if !allKnown {
			for _, o := range ops {
				if !isStrongBoolean(o) {
					continue
				}
				if o.class == pgBoolean {
					m.reason = fmt.Sprintf("%s is used as an argument of %s(), which PostgreSQL does not allow",
						boolRefusalSubject(o), name)
				} else {
					m.reason = fmt.Sprintf("the boolean value %s is used as an argument of %s(), which PostgreSQL does not allow",
						o.name, name)
				}
				return
			}
			m.reason = fmt.Sprintf("a boolean value is used as an argument of %s(), which PostgreSQL does not allow", name)
			return
		}
		subj := "the boolean expression " + name + "()"
		lo, hi := i, end+1
		for lo > 0 && m.sig.op(lo-1, "(") && m.sig.op(hi, ")") && matchingParen(m.sig, lo-1) == hi &&
			!isFunctionOpen(m.sig, lo-1) {
			lo--
			hi++
		}
		if m.sig.opIn(lo-1, numericOps) || m.sig.opIn(hi, numericOps) {
			m.reason = subj + " is used in arithmetic, which PostgreSQL does not allow"
			return
		}
		if fn, ok := enclosingFunction(m.sig, lo); ok && (boolCallRefused[fn] || fn == "ifnull") {
			display := strings.ToUpper(fn)
			if fn == "ifnull" {
				display = "COALESCE"
			}
			m.reason = fmt.Sprintf("%s is used as an argument of %s(), which PostgreSQL does not allow", subj, display)
			return
		}
	}
}

// isFunctionOpen reports whether the parenthesis at sig[open] is a function
// call's parenthesis.
func isFunctionOpen(sig sigToks, open int) bool {
	w, ok := sig.at(open - 1)
	return ok && w.kind == tokWord && !viewKeywords[strings.ToLower(w.text)]
}

// enclosingFunction returns the lower-case name of the function call whose
// parentheses hold sig[lo], if there is one.
func enclosingFunction(sig sigToks, lo int) (string, bool) {
	depth := 0
	for j := lo - 1; j >= 0; j-- {
		switch {
		case sig.op(j, ")"):
			depth++
		case sig.op(j, "("):
			if depth > 0 {
				depth--
				continue
			}
			if isFunctionOpen(sig, j) {
				return strings.ToLower(sig[j-1].text), true
			}
		}
	}
	return "", false
}

// checkBooleanResultUse refuses a boolean expression whose result is used as a
// number: in arithmetic or as an argument of a function that takes no boolean.
// The expression is sig[lo:hi]; parentheses around it are skipped.
func (m *pgMixed) checkBooleanResultUse(lo, hi int, subject string) string {
	for lo > 0 && m.sig.op(lo-1, "(") && m.sig.op(hi, ")") && matchingParen(m.sig, lo-1) == hi &&
		!isFunctionOpen(m.sig, lo-1) {
		lo--
		hi++
	}
	if m.sig.opIn(lo-1, numericOps) || m.sig.opIn(hi, numericOps) {
		return subject + " is used in arithmetic, which PostgreSQL does not allow"
	}
	if fn, ok := enclosingFunction(m.sig, lo); ok && (boolCallRefused[fn] || fn == "ifnull") {
		display := strings.ToUpper(fn)
		if fn == "ifnull" {
			display = "COALESCE"
		}
		return fmt.Sprintf("%s is used as an argument of %s(), which PostgreSQL does not allow", subject, display)
	}
	return ""
}

// union judges each position of the SELECT lists of the outermost UNION.
func (m *pgMixed) union() {
	branches := pgSelects(m.sig)
	if len(branches) < 2 {
		return
	}
	columns, _ := m.selectColumns(branches)
	for _, ops := range columns {
		m.judge("combined by UNION with", ops)
	}
}

// selectColumns returns, for each position of the SELECT lists of the branches,
// the operand of each branch, and the names the first branch gives the positions
// ("" for an expression without an alias).
func (m *pgMixed) selectColumns(branches []pgBranch) (columns [][]pgOperand, names []string) {
	for n, b := range branches {
		lo := b.Start
		if !m.sig.word(lo, "select") {
			continue
		}
		// A parenthesis after SELECT belongs to the first item.
		for lo++; m.sig.word(lo, "all") || m.sig.word(lo, "distinct"); lo++ {
		}
		if lo >= b.End {
			continue
		}
		rest := m.sig[lo:b.End]
		hi := b.End
		if ends := depth0(rest, func(i int) bool {
			return isWord(rest[i], "from") || isWord(rest[i], "where") || isWord(rest[i], "order") || isWord(rest[i], "limit")
		}); len(ends) > 0 {
			hi = lo + ends[0]
		}
		for i, item := range m.split(lo, hi) {
			start, end := item[0], item[1]
			name := ""
			if m.sig.word(end-2, "as") && end-2 > start {
				name = unquoteIdent(m.sig[end-1].text)
				end -= 2
			} else if isColumn(m.sig[start:end]) {
				name = unquoteIdent(m.sig[end-1].text)
			}
			if n == 0 {
				names = append(names, name)
			}
			if i == len(columns) {
				columns = append(columns, nil)
			}
			columns[i] = append(columns[i], m.operand(start, end))
		}
	}
	return columns, names
}

// openingParen returns the index of the parenthesis that the one at sig[closing]
// closes, or -1.
func openingParen(sig sigToks, closing int) int {
	depth := 0
	for i := closing; i >= 0; i-- {
		switch {
		case sig.op(i, ")"):
			depth++
		case sig.op(i, "("):
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}
