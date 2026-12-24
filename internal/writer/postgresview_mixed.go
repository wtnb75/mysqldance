package writer

import (
	"fmt"
	"slices"
	"strings"

	"mysqldance/internal/source"
)

// PostgreSQL does not mix boolean and integer in the branches of a CASE, at one
// position of a UNION or on the two sides of a comparison (design section 21.4).
// The left side of a simple CASE, IN and BETWEEN is compared with each WHEN
// value, element or bound, so those are judged one pair at a time.
// A boolean column next to a number is refused; next to anything whose type is
// not known, the view is output with a caution. The mix is judged only with a
// boolean column whose table is known (see resolvePGColumns); a column used as a
// condition is judged apart (see conditions).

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

// pgTypeClass is the coarse type of an operand, for CockroachDB's refusal of
// mixed IN lists (B-296). Unknown means it cannot be told from the view text.
type pgTypeClass int

const (
	pgTypeUnknown pgTypeClass = iota
	pgTypeAny                 // NULL
	pgTypeBoolean
	pgTypeNumber
	pgTypeText
	pgTypeBinary
	pgTypeTime
)

func (k pgTypeClass) phrase() string {
	switch k {
	case pgTypeBoolean:
		return "a boolean"
	case pgTypeNumber:
		return "a number"
	case pgTypeText:
		return "a string"
	case pgTypeBinary:
		return "binary data"
	case pgTypeTime:
		return "a date or time"
	}
	return "a value"
}

// pgColumnKind classifies a table column by the PostgreSQL type that
// pgColumnType gives it, as CockroachDB sees it.
func pgColumnKind(c source.ColumnDef) pgTypeClass {
	if isPGBoolean(c) {
		return pgTypeBoolean
	}
	typ, _, err := pgColumnType(c)
	if err != nil {
		return pgTypeUnknown
	}
	switch name, _, _ := strings.Cut(typ, "("); name {
	case "smallint", "integer", "bigint", "numeric", "real", "double precision":
		return pgTypeNumber
	case "varchar", "text", "json":
		return pgTypeText
	case "bytea":
		return pgTypeBinary
	case "date", "timestamp", "timestamptz", "interval":
		return pgTypeTime
	}
	return pgTypeUnknown
}

type pgOperand struct {
	class pgOperandClass
	kind  pgTypeClass
	name  string // how a warning names a boolean column or a number
	// column is true for a column whose table or view is known and that is not
	// generated: it tells a column that is not boolean from a number literal.
	column bool
}

type pgMixed struct {
	sig sigToks
	// cols[i] is the column whose name is sig[i], or nil when it is not known.
	cols     []*pgColumn
	reason   string
	cautions []string
}

// checkPGMixed returns why the view is not output, or what PostgreSQL may
// refuse in it.
func checkPGMixed(toks []viewTok, resolved map[*viewTok]pgColumn) (reason string, cautions []string) {
	m := newPGMixed(toks, resolved)
	for i := 0; i < len(m.sig) && m.reason == ""; i++ {
		switch {
		case m.sig.word(i, "case"):
			results, subject, values := m.caseOperands(i)
			m.judge("used in a CASE branch with", results)
			m.judgePairs(subject, values)
		case m.sig.word(i, "in") && m.sig.op(i+1, "("):
			m.judgePairs(m.predicateLeft(i), m.inElements(i))
		case m.sig.word(i, "between"):
			if and := m.betweenAnd(i); and >= 0 {
				m.judgePairs(m.predicateLeft(i), []pgOperand{m.operand(i+1, and), m.right(and)})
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
	m.union()
	m.conditions()
	if m.reason != "" {
		return m.reason, nil
	}
	return "", m.cautions
}

func newPGMixed(toks []viewTok, resolved map[*viewTok]pgColumn) *pgMixed {
	sig, at := sigIndex(toks)
	m := &pgMixed{sig: sig, cols: make([]*pgColumn, len(sig))}
	for i, j := range at {
		if c, ok := resolved[&toks[j]]; ok {
			m.cols[i] = &c
		}
	}
	return m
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
		m.reason = fmt.Sprintf("the boolean column %s (TINYINT(1) becomes boolean) is %s %s, which PostgreSQL does not allow",
			ops[b].name, how, ops[n].name)
		return
	}
	if find(pgUnknown) >= 0 {
		c := fmt.Sprintf("%sthe boolean column %s is %s a value whose type is not known", pgMayRefusePrefix, ops[b].name, how)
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
		return pgOperand{class: pgNumber, name: "a number", kind: pgTypeNumber}
	case hi-lo == 1 && isWord(t, "null"):
		return pgOperand{class: pgAnyType, kind: pgTypeAny}
	case hi-lo == 1 && (isWord(t, "true") || isWord(t, "false")):
		return pgOperand{class: pgAnyType, kind: pgTypeBoolean}
	case m.sig.op(lo, "-", "+"):
		// A signed number; a negated expression is not judged.
		if o := m.operand(lo+1, hi); o.class == pgNumber && o.name == "a number" {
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
			return pgOperand{class: pgUnknown}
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
	case !ok || t.kind == tokWord && (isWord(t, "case") || m.sig.op(i+1, "(")):
		return pgOperand{class: pgUnknown}
	case m.sig.op(i, "("):
		end = matchingParen(m.sig, i) + 1
	case t.kind == tokIdent:
		for m.sig.op(end, ".") && m.sig.ident(end+1) {
			end += 2
		}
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

// checkCockroachDBInList refuses an IN list whose elements have different
// types, and a list whose type does not match its left side. CockroachDB
// requires one type for the whole IN, which PostgreSQL does not always do (for
// example NULL IN (flag, 1)); see B-296.
func checkCockroachDBInList(toks []viewTok, resolved map[*viewTok]pgColumn) string {
	m := newPGMixed(toks, resolved)
	for i := range m.sig {
		if !m.sig.word(i, "in") || !m.sig.op(i+1, "(") {
			continue
		}
		list := pgTypeUnknown
		for _, o := range m.inElements(i) {
			if o.kind == pgTypeUnknown || o.kind == pgTypeAny {
				continue
			}
			if list == pgTypeUnknown {
				list = o.kind
				continue
			}
			if list != o.kind {
				return fmt.Sprintf("the IN list mixes %s and %s, which CockroachDB does not allow", list.phrase(), o.kind.phrase())
			}
		}
		if list == pgTypeUnknown {
			continue
		}
		left := m.predicateLeft(i)
		if left.kind == pgTypeUnknown || left.kind == pgTypeAny {
			continue
		}
		if left.kind != list {
			return fmt.Sprintf("the IN list compares %s with %s, which CockroachDB does not allow", left.kind.phrase(), list.phrase())
		}
	}
	return ""
}
