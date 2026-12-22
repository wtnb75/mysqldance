package source

import (
	"context"
	"fmt"
	"strings"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// unassignedColumn is c as rawCheckSelect takes it.
func unassignedColumn(c columnRow) sqlvalue.Column {
	return sqlvalue.Column{Name: c.name, CharacterSet: c.charset}
}

// unassignedQuery is the query that counts, in one pass over the table, the
// values of each of cols that the dump would read the original bytes of. The
// condition is the item of the dump itself (rawCheckSelect), so that the two
// cannot differ: it also holds where the conversion gives NULL, which a negated
// comparison would not count. A column with only NULL gives 0, not NULL.
func (s *Snapshot) unassignedQuery(table string, cols []columnRow) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = "COALESCE(SUM((" + rawCheckSelect(unassignedColumn(c)) + ") IS NOT NULL), 0)"
	}
	return "SELECT " + strings.Join(parts, ", ") + " FROM " + s.qualified(table)
}

// unassignedFindings is the check C17 for the tables (base tables, sorted by
// name): one result for each column that holds a value with bytes its character
// set has no character for, with the number of them. It reads each table with a
// column of such a character set once, and no other. A generated column is left
// out, as the dump does not write it. A column that cannot be read, because a
// statement with its name or with that of its table or database cannot be sent,
// is an unknown result, not left out silently. No value is in a result.
func (s *Snapshot) unassignedFindings(ctx context.Context, tables []string, opt InspectOptions) ([]finding.Finding, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	columns, err := s.queryColumns(ctx)
	if err != nil {
		return nil, err
	}
	var out []finding.Finding
	for _, t := range tables {
		var targets []columnRow
		for _, c := range columns[t] {
			switch {
			case !hasUnassignedCodes(c.charset) || c.generated:
			case !sendable(c.name):
				out = append(out, unassignedUnsent(t, c, "its name"))
			default:
				targets = append(targets, c)
			}
		}
		if len(targets) == 0 {
			continue
		}
		query := s.unassignedQuery(t, targets)
		// The guard looks into quoted names too, so the names of the table and of
		// the database can make it refuse the query, which would stop the whole
		// check.
		if checkReadOnlyStatement(query) != nil {
			for _, c := range targets {
				out = append(out, unassignedUnsent(t, c, "the name of its table or database"))
			}
			continue
		}
		counts, err := s.countRow(ctx, query, len(targets))
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t), err)
		}
		for i, n := range counts {
			if n > 0 {
				out = append(out, unassignedFinding(t, targets[i], n, opt))
			}
		}
	}
	return out, nil
}

// unassignedFinding is the check C17 for the n values of column c of table. The
// dump of --target mysql writes their original bytes; that of the other targets
// stops on the first, unless --replace-unmappable is given. The Object is
// "table.column"; the caller puts the database in front.
func unassignedFinding(table string, c columnRow, n int64, opt InspectOptions) finding.Finding {
	f := finding.Finding{ID: "C17", Scope: finding.Column, Object: table + "." + c.name}
	what := fmt.Sprintf("%d value(s) of column %s have bytes that character set %s has no character for",
		n, sqlvalue.QuoteIdent(c.name), c.charset)
	switch {
	case opt.Target == "" || opt.Target == TargetMySQL:
		f.Severity = finding.Info
		f.Message = what + "; a dump writes them as hex literals on its own, keeping the original bytes" +
			" (--target sqlite and postgres stop on them without --replace-unmappable)"
	case opt.ReplaceUnmappable:
		f.Severity = finding.Warn
		f.Message = what + "; with --replace-unmappable a dump with --target " + opt.Target +
			" goes on, and they are written as \"?\""
	default:
		f.Severity = finding.Error
		f.Message = what + "; a dump with --target " + opt.Target + " stops on the first" +
			" (--target mysql keeps the original bytes on its own)"
		f.Recommend = []string{"--target mysql", "--replace-unmappable"}
	}
	return f
}

// unassignedUnsent is the result of C17 for a column that is not read, since a
// statement with name (what of the column cannot be sent) is refused by
// checkReadOnlyStatement.
func unassignedUnsent(table string, c columnRow, name string) finding.Finding {
	return finding.Finding{ID: "C17", Severity: finding.Unknown, Scope: finding.Column, Object: table + "." + c.name,
		Message: "column " + sqlvalue.QuoteIdent(c.name) + " is " + c.charset + ", but its values were not read: check does not send" +
			" a statement with " + name + " (it has a ;, a #, -- or /* in it, or words of a SELECT that locks or writes," +
			" such as FOR UPDATE or SLEEP())"}
}
