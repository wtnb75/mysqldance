package writer

import (
	"slices"
	"strings"

	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// convertCheck turns the expression of a CHECK constraint (CHECK_CLAUSE, MySQL
// syntax) into the text that goes between the parentheses of CHECK (...) in the
// dialect d. It uses the same allow list as the views (lexView and viewConv), so
// an expression that is not understood is refused, never carried over as it is.
// If it cannot, reason says why and expr is empty. caution lists what in the
// converted expression may give a result that differs from MySQL.
// cols holds the columns that the target table has, by name in lower case
// (column names do not depend on case in MySQL, MariaDB, SQLite or PostgreSQL).
// env is set for PostgreSQL only (see pgCheckContext): it holds the boolean
// columns of this table, which the allow list of the views refuses to use as
// numbers.
func convertCheck(d *viewDialect, env *pgViewEnv, clause string, cols map[string]source.ColumnDef) (expr string, caution []string, reason string) {
	toks, reason := lexView(strings.TrimSpace(clause), d.target)
	if reason != "" {
		return "", nil, reason
	}
	sig := sigOf(toks)
	if len(sig) == 0 {
		return "", nil, "its expression is empty"
	}
	// The clause names the columns of its own table only, in backticks and without
	// the table (information_schema prints it so).
	for i, t := range sig {
		// TRUE and FALSE are keywords of SQLite 3.23 and later. Older versions read
		// them as column names, which CREATE TABLE refuses, and 3.7.16 is the oldest
		// version that is supported. The views pass them, as a view is not checked
		// until it is queried. In PostgreSQL they are boolean, and a comparison with
		// an integer column (qty <> false) is an error that nothing here can see
		// without the type of the other operand.
		if t.kind == tokWord && (strings.EqualFold(t.text, "true") || strings.EqualFold(t.text, "false")) {
			return "", nil, strings.ToUpper(t.text) + " cannot be converted to " + d.target
		}
		if t.kind != tokIdent {
			continue
		}
		if sig.op(i-1, ".") || sig.op(i+1, ".") {
			return "", nil, "a qualified column name cannot be converted to " + d.target
		}
		name := unquoteIdent(t.text)
		col, ok := cols[strings.ToLower(name)]
		if !ok {
			return "", nil, "it uses the column " + sqlvalue.QuoteIdent(name) + ", which is not output"
		}
		// SQLite gives a DECIMAL column TEXT affinity and compares it with a number
		// as text ('10.00' < '5'); a binary column is a BLOB, which is never equal to
		// a text literal. Either way the constraint would refuse rows MySQL accepts.
		if d.postgresql {
			// A binary column is bytea, which a text literal does not mean the same
			// for as in MySQL.
			typ, _, err := pgColumnType(col)
			if err != nil {
				return "", nil, "it uses the column " + sqlvalue.QuoteIdent(name) + ": " + err.Error()
			}
			if typ == "bytea" {
				return "", nil, "it uses the column " + sqlvalue.QuoteIdent(name) + ", which PostgreSQL holds as bytea"
			}
		} else if typ, _ := sqliteType(col); isNumericText(col) || typ == "BLOB" {
			return "", nil, "it uses the column " + sqlvalue.QuoteIdent(name) + ", which " + d.target + " holds as " + typ
		}
	}

	c := &viewConv{d: d, env: env, bare: true, caution: map[string]bool{}}
	out := strings.TrimSpace(c.convert(toks))
	if c.reason != "" {
		return "", nil, c.reason
	}
	if reason := refusedComparison(sig, cols, d.target); reason != "" {
		return "", nil, reason
	}
	// MySQL writes the whole clause in parentheses; CHECK (...) has its own.
	// convert writes "(" and ")" as they are, so out starts and ends with the
	// parentheses that sig starts and ends with (review ledger R-295).
	if sig.op(0, "(") && matchingParen(sig, 0) == len(sig)-1 {
		out = strings.TrimSpace(out[1 : len(out)-1])
	}
	if ordersCaseInsensitiveText(sig, cols) {
		if d.postgresql {
			c.caution[cautionCaseTextPG] = true
		} else {
			c.caution[cautionCaseText] = true
		}
	}
	for _, k := range cautionOrder {
		if c.caution[k] {
			caution = append(caution, k)
		}
	}
	return out, caution, ""
}

// ordersCaseInsensitiveText reports whether the expression orders or matches
// (LIKE) the value of a case-insensitive text column, where the collation may
// decide the result. The constraints that compare such a column for equality are
// not output (refusedComparison).
func ordersCaseInsensitiveText(sig sigToks, cols map[string]source.ColumnDef) bool {
	var operands []sigToks
	for _, c := range checkComparisons(sig) {
		operands = append(operands, c.left, c.right)
	}
	for i := range sig {
		if sig.word(i, "like") {
			operands = append(operands, operandBefore(sig, i), sig[i+1:operandEnd(sig, i+1)])
		}
	}
	return slices.ContainsFunc(operands, func(o sigToks) bool {
		return slices.ContainsFunc(operandColumns(o, cols), isCaseInsensitiveText)
	})
}
