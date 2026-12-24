package source

import (
	"context"
	"fmt"
	"strings"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// unassignedColumn is c as lossCheckSelect takes it.
func unassignedColumn(c columnRow) sqlvalue.Column {
	return sqlvalue.Column{Name: c.name, CharacterSet: c.charset}
}

// unassignedQuery is the query that counts, in one pass over the table, the
// values of each of cols that the dump would read the original bytes of. The
// condition is the item of the dump itself (lossCheckSelect), so that the two
// cannot differ: it also holds where the conversion gives NULL, which a negated
// comparison would not count. A table without rows gives 0, not NULL.
//
// With overHex, a second count of each column follows, in the same order: the
// values among them whose HEX the server does not give, on which the dump of
// --target mysql stops (B-278).
func (s *Snapshot) unassignedQuery(table string, cols []columnRow, overHex bool) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = "COALESCE(SUM(" + lossCheckSelect(unassignedColumn(c)) + "), 0)"
	}
	if overHex {
		for _, c := range cols {
			col := unassignedColumn(c)
			parts = append(parts, "COALESCE(SUM(("+lossCheckSelect(col)+") = 1 AND ("+rawCheckSelect(col)+") IS NULL), 0)")
		}
	}
	return "SELECT " + strings.Join(parts, ", ") + " FROM " + s.qualified(table)
}

// unassignedFindings is the check C17 for the tables (base tables, sorted by
// name): one result for each column that holds a value with bytes its character
// set has no character for, with the number of them. It reads each table with a
// column of such a character set once, and no other. A generated column is left
// out, as the dump does not write it. No value is in a result.
func (s *Snapshot) unassignedFindings(ctx context.Context, tables []string, opt InspectOptions) ([]finding.Finding, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	columns, err := s.queryColumns(ctx)
	if err != nil {
		return nil, err
	}
	// Only the dump of --target mysql reads the original bytes.
	overHex := opt.Target == "" || opt.Target == TargetMySQL
	var out []finding.Finding
	for _, t := range tables {
		var targets []columnRow
		for _, c := range columns[t] {
			if hasUnassignedCodes(c.charset) && !c.generated {
				targets = append(targets, c)
			}
		}
		if len(targets) == 0 {
			continue
		}
		n := len(targets)
		if overHex {
			n *= 2
		}
		counts, err := s.countRow(ctx, s.unassignedQuery(t, targets, overHex), n)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t), err)
		}
		for i, c := range targets {
			if counts[i] == 0 {
				continue
			}
			var noHex int64
			if overHex {
				noHex = counts[len(targets)+i]
			}
			out = append(out, unassignedFinding(t, c, counts[i], noHex, opt))
		}
	}
	return out, nil
}

// unassignedFinding is the check C17 for the n values of column c of table. The
// dump of --target mysql writes their original bytes, and stops if noHex of them
// have no HEX; that of the other targets stops on the first, unless
// --replace-unmappable is given. The Object is "table.column"; the caller puts
// the database in front.
func unassignedFinding(table string, c columnRow, n, noHex int64, opt InspectOptions) finding.Finding {
	f := finding.Finding{ID: "C17", Scope: finding.Column, Object: table + "." + c.name}
	what := fmt.Sprintf("%d value(s) of column %s have bytes that character set %s has no character for",
		n, sqlvalue.QuoteIdent(c.name), c.charset)
	switch {
	case (opt.Target == "" || opt.Target == TargetMySQL) && noHex > 0:
		f.Severity = finding.Error
		f.Message = what + fmt.Sprintf("; a dump stops on %d of them, whose hex the server cannot return within"+
			" max_allowed_packet (raise it on the server to more than twice the size of the value)", noHex)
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
