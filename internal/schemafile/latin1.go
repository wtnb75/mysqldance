package schemafile

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// ColumnRewrite names a column of a CREATE TABLE statement that
// --latin1-as makes utf8mb4 (B-127, B-260). Type is the column type as
// information_schema gives it, From the latin1 collation of the column
// (COLLATION_NAME, which holds also when the statement does not repeat it) and
// To the utf8mb4 collation it gets.
type ColumnRewrite struct {
	Column, Type, From, To string
}

// RewriteLatin1Columns returns createTable, a SHOW CREATE TABLE statement, with
// the declaration of each column in cols changed to CHARACTER SET utf8mb4 COLLATE
// <To>. The line of a column starts with its quoted name and its type; what
// follows the type is one of
//
//	CHARACTER SET latin1 COLLATE <From>
//	COLLATE <From>
//	nothing (the column takes the table's character set and collation)
//
// and each of them becomes the same clause. Anything else after the type that
// starts a character set or a collation is an error, and so are a column that is
// not found or found twice, a type that does not match and a collation that
// differs from From: the rewrite does not guess at a form it has not read. The
// text after the clause, and the rest of the statement, are kept as they are, so
// the table's own DEFAULT CHARSET stays latin1. With no cols the statement is
// returned unchanged.
func RewriteLatin1Columns(createTable string, cols []ColumnRewrite) (string, error) {
	if len(cols) == 0 {
		return createTable, nil
	}
	items, optStart, _, ok := createParts(createTable)
	if !ok {
		return "", errors.New("cannot parse the CREATE TABLE statement")
	}
	// The items are the text between the parentheses cut at its commas, so they
	// join back to it, and it ends just before the closing parenthesis.
	bodyStart := optStart - 1 - len(strings.Join(items, ","))
	items = slices.Clone(items)
	done := make(map[string]bool, len(cols))
	for _, c := range cols {
		if done[c.Column] {
			return "", fmt.Errorf("column %s is named twice", sqlvalue.QuoteIdent(c.Column))
		}
		done[c.Column] = true
		idx := -1
		for i, item := range items {
			if strings.HasPrefix(strings.TrimLeft(item, " \t\n"), sqlvalue.QuoteIdent(c.Column)+" ") {
				if idx >= 0 {
					return "", fmt.Errorf("column %s is defined twice", sqlvalue.QuoteIdent(c.Column))
				}
				idx = i
			}
		}
		if idx < 0 {
			return "", fmt.Errorf("column %s is not in the CREATE TABLE statement", sqlvalue.QuoteIdent(c.Column))
		}
		item, err := rewriteColumnItem(items[idx], c)
		if err != nil {
			return "", err
		}
		items[idx] = item
	}
	return createTable[:bodyStart] + strings.Join(items, ",") + createTable[optStart-1:], nil
}

// atBoundary reports whether s is empty or starts at a space or a newline: the
// token before it is complete.
func atBoundary(s string) bool { return s == "" || s[0] == ' ' || s[0] == '\n' }

// rewriteColumnItem rewrites the character set and collation of one column
// definition (see RewriteLatin1Columns).
func rewriteColumnItem(item string, c ColumnRewrite) (string, error) {
	quoted := sqlvalue.QuoteIdent(c.Column)
	head := strings.Index(item, quoted+" ") + len(quoted) + 1
	tail, ok := strings.CutPrefix(item[head:], c.Type)
	if !ok || !atBoundary(tail) {
		return "", fmt.Errorf("column %s: its definition does not start with the type %q that the catalog gives", quoted, c.Type)
	}
	clause := " CHARACTER SET utf8mb4 COLLATE " + c.To
	for _, old := range []string{" CHARACTER SET latin1 COLLATE " + c.From, " COLLATE " + c.From} {
		if after, ok := strings.CutPrefix(tail, old); ok && atBoundary(after) {
			return item[:head+len(c.Type)] + clause + after, nil
		}
	}
	if strings.HasPrefix(tail, " CHARACTER SET ") || strings.HasPrefix(tail, " COLLATE ") {
		return "", fmt.Errorf("column %s: its character set or collation clause is not CHARACTER SET latin1 COLLATE %s or COLLATE %s (the collation the catalog gives)",
			quoted, c.From, c.From)
	}
	return item[:head+len(c.Type)] + clause + tail, nil
}
