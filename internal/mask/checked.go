package mask

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// CatalogCheck is a CHECK constraint of a table: its name and its expression as
// the catalog reports it (empty on a server that has no CHECK_CONSTRAINTS).
// NotEnforced is set for a constraint declared NOT ENFORCED, which the server
// never evaluates.
type CatalogCheck struct {
	Name        string
	Clause      string
	NotEnforced bool
}

// CatalogPartition is the partitioning of a table, or its subpartitioning when
// Sub is set: the method (RANGE, LIST, HASH, KEY, ..., with COLUMNS and LINEAR
// where they apply) and the expression the server keeps, which for the COLUMNS
// methods and KEY is the list of columns.
type CatalogPartition struct {
	Method     string
	Expression string
	Sub        bool
}

// checkedTransform reports whether a transform writes a value that the rule
// file chose (fixed) or NULL (nullify), which the checks below cannot see the
// effect of.
func checkedTransform(use string) bool {
	return use == fixedTransform.Name || use == nullifyTransform.Name
}

// checkReaders lists what, in the table, reads the column in an expression the
// server evaluates when a row is inserted: an enforced CHECK constraint and a
// partition expression. The expressions are not evaluated: the column is looked
// for as an identifier (exprMentionsColumn), which can only err on the side of
// naming a constraint that does not read it. The result names the constraint or
// the kind of partitioning, never the expression, which may hold a value.
func (t CatalogTable) checkReaders(column string) []string {
	var out []string
	for _, c := range t.Checks {
		if !c.NotEnforced && exprMentionsColumn(c.Clause, column) {
			out = append(out, fmt.Sprintf("CHECK constraint %q", c.Name))
		}
	}
	for _, p := range t.Partitions {
		if !exprMentionsColumn(p.Expression, column) {
			continue
		}
		kind := "partition"
		if p.Sub {
			kind = "subpartition"
		}
		out = append(out, fmt.Sprintf("%s %s", p.Method, kind))
	}
	return out
}

// checkedError is the error of a fixed or nullify rule on a column that a CHECK
// constraint or a partition expression reads, without `checked: true`.
func checkedError(t Transform, col CatalogColumn, tbl CatalogTable, readers []string) error {
	return fmt.Errorf("transform %q writes a value that the dump does not test against the CHECK constraints and partition rules that read column %q of table %q (%s): the restore can fail on it. Once you have checked that the value fits, write `checked: true` in the rule",
		t.Name, col.Name, tbl.Name, strings.Join(readers, ", "))
}

// exprMentionsColumn reports whether the expression holds the column as an
// identifier, quoted with backticks or not. Text in a string literal or a
// comment is skipped. Names are compared without regard to case. It is a
// lexical approximation: a function or keyword named like the column also
// counts, which only makes the rule ask for `checked: true`.
func exprMentionsColumn(expr, column string) bool {
	i := 0
	for i < len(expr) {
		c := expr[i]
		switch {
		case c == '\'' || c == '"':
			i = skipQuoted(expr, i)
		case c == '`':
			name, next := readBacktick(expr, i)
			if strings.EqualFold(name, column) {
				return true
			}
			i = next
		case c == '/' && i+1 < len(expr) && expr[i+1] == '*':
			end := strings.Index(expr[i+2:], "*/")
			if end < 0 {
				return false
			}
			i += 2 + end + 2
		case c == '#':
			i = skipLine(expr, i)
		case c == '-' && i+2 < len(expr) && expr[i+1] == '-' && isSpaceOrControl(expr[i+2]):
			i = skipLine(expr, i)
		case isIdentByte(c):
			j := i
			for j < len(expr) && isIdentByte(expr[j]) {
				j++
			}
			// A token of digits only is a number, not a name (a column named like one
			// is always quoted).
			if strings.Trim(expr[i:j], "0123456789") != "" && strings.EqualFold(expr[i:j], column) {
				return true
			}
			i = j
		default:
			i++
		}
	}
	return false
}

// isIdentByte reports whether a byte can be part of an unquoted identifier:
// letters, digits, _, $ and every byte of a non-ASCII character.
func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

func isSpaceOrControl(c byte) bool { return c <= ' ' }

// skipQuoted returns the offset after the string literal that opens at i: a
// backslash escapes the next byte and a doubled quote is one quote. An
// unterminated literal runs to the end.
func skipQuoted(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case q:
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(s)
}

// readBacktick reads the quoted identifier that opens at i (a doubled backtick
// is one) and returns it with the offset after it.
func readBacktick(s string, i int) (string, int) {
	var b strings.Builder
	for j := i + 1; j < len(s); j++ {
		if s[j] != '`' {
			b.WriteByte(s[j])
			continue
		}
		if j+1 < len(s) && s[j+1] == '`' {
			b.WriteByte('`')
			j++
			continue
		}
		return b.String(), j + 1
	}
	return b.String(), len(s)
}

func skipLine(s string, i int) int {
	if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
		return i + n + 1
	}
	return len(s)
}

// uniqueReader returns the name of the first unique index of the table that
// reads the column without naming it (B-221): through an expression key part or
// through a generated column, which may read it through other generated
// columns. The dump cannot compare the rows on such a value. Whether an
// expression reads a column is decided by exprMentionsColumn, which can only err
// on the side of refusing. It returns "" if no index does.
func (t CatalogTable) uniqueReader(column string) string {
	// The column, then the generated columns that read one of the list. A name is
	// listed once, so a cycle that the lexical match sees ends.
	names := []string{column}
	for i := 0; i < len(names); i++ {
		for _, c := range t.Columns {
			if c.Generated && !containsFold(names, c.Name) && exprMentionsColumn(c.GenExpr, names[i]) {
				names = append(names, c.Name)
			}
		}
	}
	for _, ix := range t.Indexes {
		if !ix.Unique {
			continue
		}
		for _, name := range names[1:] {
			if containsFold(ix.Columns, name) {
				return ix.Name
			}
		}
		for _, expr := range ix.Expressions {
			if slices.ContainsFunc(names, func(name string) bool { return exprMentionsColumn(expr, name) }) {
				return ix.Name
			}
		}
	}
	return ""
}

// uniqueReaderError is the error of a transform that breaks keys on a column a
// unique index reads through an expression or a generated column. It names the
// index, never the expression, which may hold a value. canCheck says that the
// rule may be written with `checked: true`, which a rule with paths may not.
func uniqueReaderError(use string, col CatalogColumn, tbl CatalogTable, index string, canCheck bool) error {
	hint := ""
	if canCheck {
		hint = ". Once you have checked that the rows stay unique, write `checked: true` in the rule"
	}
	return fmt.Errorf("transform %q cannot be used on column %q of table %q: the unique index %q reads it through an expression or a generated column, so a collision cannot be detected%s",
		use, col.Name, tbl.Name, index, hint)
}

// keyBreakingUse returns the transform of the first path that BreaksKeys, or "".
func keyBreakingUse(leaves []*pathLeaf, reg *Registry) string {
	for _, l := range leaves {
		if t, ok := reg.Lookup(l.use); ok && t.BreaksKeys {
			return l.use
		}
	}
	return ""
}
