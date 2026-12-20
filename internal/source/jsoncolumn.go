package source

import (
	"context"
	"strings"
)

// MariaDB has no JSON type: a column declared JSON is a LONGTEXT with a CHECK
// (json_valid(`column`)), and the catalog and the driver report LONGTEXT (B-205).
// The rules of a JSON column (paths) and the reading of its value as JSON need to
// tell such a column, so a column of a dialect with jsonCheckAlias that is a
// LONGTEXT with an enforced CHECK that is nothing but json_valid of that column
// is read as JSON. A miss is allowed (a column whose CHECK was dropped or
// written otherwise stays text); a column that is not JSON must never be read as
// JSON.

// jsonValidColumn returns the column that clause tests with json_valid and
// nothing else, and false for any other expression. The clause may be wrapped in
// parentheses and the column may be quoted with backticks (a backtick inside is
// doubled); the function name is not case sensitive.
func jsonValidColumn(clause string) (string, bool) {
	s := strings.TrimSpace(clause)
	// Peel the parentheses around the whole expression.
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && wrapsAll(s) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	const fn = "json_valid"
	if len(s) < len(fn) || !strings.EqualFold(s[:len(fn)], fn) {
		return "", false
	}
	s = strings.TrimSpace(s[len(fn):])
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		return "", false
	}
	s = strings.TrimSpace(s[1 : len(s)-1])
	if s == "" {
		return "", false
	}
	if s[0] == '`' {
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] != '`' {
				b.WriteByte(s[i])
				continue
			}
			if i+1 < len(s) && s[i+1] == '`' {
				b.WriteByte('`')
				i++
				continue
			}
			// The closing backtick must end the argument.
			if i != len(s)-1 || b.Len() == 0 {
				return "", false
			}
			return b.String(), true
		}
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isName := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$' || c >= 0x80
		if !isName {
			return "", false
		}
	}
	return s, true
}

// wrapsAll reports whether the first parenthesis of s closes at its end, so that
// "(a) AND (b)" is not taken for a wrapped expression. Backtick quoted names are
// skipped, a string literal is not expected (and makes a nonsense answer only
// for an expression that is refused anyway).
func wrapsAll(s string) bool {
	depth := 0
	inName := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '`':
			inName = !inName
		case inName:
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i == len(s)-1
			}
		}
	}
	return false
}

// jsonColumnSet returns the lower-cased names, among longtext (the names of the
// LONGTEXT columns of a table), of the columns that an enforced CHECK in checks
// tests with json_valid alone. Column names are compared without regard to case,
// as MariaDB does.
func jsonColumnSet(checks []CheckDef, longtext []string) map[string]bool {
	text := make(map[string]bool, len(longtext))
	for _, n := range longtext {
		text[strings.ToLower(n)] = true
	}
	out := map[string]bool{}
	for _, c := range checks {
		if !c.Enforced {
			continue
		}
		if col, ok := jsonValidColumn(c.Clause); ok && text[strings.ToLower(col)] {
			out[strings.ToLower(col)] = true
		}
	}
	return out
}

// markJSONColumns sets json on the rows of the columns of every table of columns
// that are JSON by their CHECK (see the top of this file). It does nothing on a
// dialect that has a JSON type.
func (s *Snapshot) markJSONColumns(ctx context.Context, columns map[string][]columnRow) error {
	if !s.dialect.jsonCheckAlias {
		return nil
	}
	defs := make(map[string]*TableDef, len(columns))
	for table := range columns {
		defs[table] = &TableDef{}
	}
	if err := s.defChecks(ctx, defs); err != nil {
		return err
	}
	for table, rows := range columns {
		checks := defs[table].Checks
		if len(checks) == 0 {
			continue
		}
		var longtext []string
		for _, c := range rows {
			if strings.EqualFold(c.dataType, "longtext") {
				longtext = append(longtext, c.name)
			}
		}
		set := jsonColumnSet(checks, longtext)
		for i := range rows {
			if strings.EqualFold(rows[i].dataType, "longtext") && set[strings.ToLower(rows[i].name)] {
				rows[i].json = true
			}
		}
	}
	return nil
}
