package source

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"mysqldance/internal/finding"
	"mysqldance/internal/latin1"
	"mysqldance/internal/sqlvalue"
)

// latin1Examples is the number of rows C12 names for a column.
const latin1Examples = 5

// latin1Column is a column that C12 reports on.
type latin1Column struct{ db, table, column string }

// latin1Tally counts the values of one column that hold a byte that is not
// ASCII, and keeps the keys of the first rows of each kind.
type latin1Tally struct {
	valid, invalid         int64
	validKeys, invalidKeys []string
}

// add counts the value v, the bytes as stored, and returns the list that the name
// of its row goes into, nil when it is not kept: v does not count, or the list of
// its kind is full. NULL and ASCII values do not count: a row is
// read because one of its columns is not ASCII, not each of them. Whether it is
// UTF-8 is decided as the dump decides it (utf8.Valid, design 13.7): the server
// cannot say, since with sql_mode = ” its CONVERT gives no NULL for bad bytes.
func (t *latin1Tally) add(v []byte) *[]string {
	if !slices.ContainsFunc(v, func(b byte) bool { return b >= utf8.RuneSelf }) {
		return nil
	}
	n, keys := &t.valid, &t.validKeys
	if !utf8.Valid(v) {
		n, keys = &t.invalid, &t.invalidKeys
	}
	*n++
	if len(*keys) >= latin1Examples {
		return nil
	}
	return keys
}

// latin1Finding is the check C12 for one column (design 14.4), and false when the
// column has no value that is not ASCII. The severity does not depend on the
// target; the recommendation of --latin1-as-utf8 does, and on version, the
// SELECT VERSION() of the server. The Object is "table.column"; the caller puts
// the database in front.
func latin1Finding(c latin1Column, t latin1Tally, opt InspectOptions, version string) (finding.Finding, bool) {
	if t.valid+t.invalid == 0 {
		return finding.Finding{}, false
	}
	f := finding.Finding{ID: "C12", Severity: finding.Warn, Scope: finding.Column, Object: c.table + "." + c.column}
	what := "column " + sqlvalue.QuoteIdent(c.column) + " is latin1 and "
	const doubt = " (short values, or only a few of them, cannot be told apart from real latin1)"
	var examples []string
	switch {
	case t.valid == 0:
		f.Severity = finding.Info
		f.Message = fmt.Sprintf("%shas %d value(s) with non-ASCII bytes, none valid UTF-8: it is likely real latin1"+
			" (or another encoding such as cp932), and nothing needs to be done", what, t.invalid)
	case t.invalid > 0:
		f.Message = fmt.Sprintf("%smixes UTF-8 with other bytes: %d value(s) with non-ASCII bytes are valid UTF-8 and %d are not;"+
			" --latin1-as-utf8 would be an error for it, so fix the data or do not name the column%s",
			what, t.valid, t.invalid, doubt)
		examples = t.invalidKeys
	default:
		f.Message = fmt.Sprintf("%shas %d value(s) with non-ASCII bytes, all valid UTF-8: it likely holds UTF-8%s", what, t.valid, doubt)
		advice, recommend := latin1Advice(c, opt, version)
		f.Message += advice
		f.Recommend = recommend
		examples = t.validKeys
	}
	if len(examples) > 0 {
		f.Message += "; examples: " + strings.Join(examples, "; ")
	}
	return f, true
}

// latin1Advice is what C12 says about --latin1-as-utf8 for a column whose values
// are all valid UTF-8: the flag is recommended only where a dump accepts it.
func latin1Advice(c latin1Column, opt InspectOptions, version string) (string, []string) {
	mysqlTarget := opt.Target == "" || opt.Target == TargetMySQL
	if mysqlTarget && !latin1RewriteSupported(version) {
		return "; --latin1-as-utf8 with --target mysql is supported only for MySQL 8.0 and 8.4", nil
	}
	spec, ok := latin1Spec(c)
	if !ok {
		return "; --latin1-as-utf8 cannot name this column (a dot in the database or column name, or a name that is only *)", nil
	}
	arg, ok := shellArg(spec)
	if !ok {
		return "; no --latin1-as-utf8 is recommended: a name of this column has a control or format character or a line separator", nil
	}
	advice := "; to read it as UTF-8, use --latin1-as-utf8"
	if mysqlTarget {
		advice += " (with --target mysql it can still be an error: a non-ASCII DEFAULT, COMMENT or ENUM / SET member," +
			" the collation, a generated latin1 column that reads it, or a foreign key)"
	}
	return advice, []string{"--latin1-as-utf8 " + arg}
}

// shellArg returns s as one word of a POSIX shell, for a recommendation that is
// pasted into a command line: as it is where the shell reads nothing in it, else
// single-quoted. It is false for s that finding.Escape would change (a control or
// format character, U+2028, U+2029, a byte that is not UTF-8), which is not
// recommended at all. Other characters that do not print (U+3000, U+00A0,
// private use) are quoted.
func shellArg(s string) (string, bool) {
	if finding.Escape(s) != s {
		return "", false
	}
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune("_.-", r)
	}
	if !strings.ContainsFunc(s, func(r rune) bool { return !plain(r) }) {
		return s, true
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", true
}

// latin1Spec returns the DB.TABLE.COLUMN that names c, and false when no spec
// does: the parts must come back from the parser of the flag, and a part that is
// the wildcard would name more than the column.
func latin1Spec(c latin1Column) (string, bool) {
	spec := c.db + "." + c.table + "." + c.column
	parsed, err := latin1.ParseSpecs([]string{spec})
	if err != nil || parsed[0].DB != c.db || parsed[0].Table != c.table || parsed[0].Column != c.column ||
		slices.Contains([]string{c.db, c.table, c.column}, latin1.Wildcard) {
		return "", false
	}
	return spec, true
}

// shownKey returns the columns of key, in key order, when C12 may show the key of
// a row, and nil when it gives counts only: there is no key (the rows have no
// order), a key column is latin1 (its value is not shown, as in rowName), is
// generated (rowName cannot show it either), cannot be seen by the account or has
// a name that cannot be sent (sendable), or
// a key column or a target has a mask tag (which may be there to keep the key out
// of logs).
func shownKey(key []string, cols []columnRow, targets []string, tagged map[string]bool) []columnRow {
	if slices.ContainsFunc(targets, func(c string) bool { return tagged[c] }) {
		return nil
	}
	var out []columnRow
	for _, k := range key {
		i := slices.IndexFunc(cols, func(c columnRow) bool { return c.name == k })
		if i < 0 || cols[i].generated || strings.EqualFold(cols[i].charset, "latin1") || tagged[k] || !sendable(k) {
			return nil
		}
		out = append(out, cols[i])
	}
	return out
}

// latin1Unsent is the result of C12 for a latin1 column that is not read, since
// its name cannot be sent (sendable).
func latin1Unsent(table, column string) finding.Finding {
	return finding.Finding{ID: "C12", Severity: finding.Unknown, Scope: finding.Column, Object: table + "." + column,
		Message: "column " + sqlvalue.QuoteIdent(column) + " is latin1, but its values were not read: check does not send" +
			" a statement with its name (it has a ;, a #, -- or /* in it, or words of a SELECT that locks or writes," +
			" such as FOR UPDATE or SLEEP())"}
}

// sendable tells whether a query that names the column passes
// checkReadOnlyStatement, which looks into quoted names too.
func sendable(column string) bool {
	return checkReadOnlyStatement("SELECT "+sqlvalue.QuoteIdent(column)) == nil
}

// latin1Query reads, in one pass over the table, the key items (keys, "" for
// none) and the stored bytes of targets, for the rows where one of targets holds
// a byte that is not ASCII. The bytes are compared as binary, so no collation
// decides: the conversion to ascii changes every such byte.
func (s *Snapshot) latin1Query(table, keys string, targets []string, orderBy string) string {
	var items, where []string
	if keys != "" {
		items = append(items, keys)
	}
	for _, c := range targets {
		raw := "CAST(" + sqlvalue.QuoteIdent(c) + " AS BINARY)"
		items = append(items, raw)
		where = append(where, raw+" <> CAST(CONVERT("+sqlvalue.QuoteIdent(c)+" USING ascii) AS BINARY)")
	}
	return "SELECT " + strings.Join(items, ", ") + " FROM " + s.qualified(table) +
		" WHERE " + strings.Join(where, " OR ") + orderBy
}

// latin1Findings is the check C12 for the tables (base tables, sorted by name):
// one result for each latin1 column, not a generated one, that holds a value that
// is not ASCII. It reads each table with such a column once. A column whose name
// cannot be sent is an unknown result, not left out silently. The Object is
// "table.column".
func (s *Snapshot) latin1Findings(ctx context.Context, tables []string, opt InspectOptions) ([]finding.Finding, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	columns, err := s.queryColumns(ctx)
	if err != nil {
		return nil, err
	}
	targets := map[string][]string{}
	var out []finding.Finding
	for _, t := range tables {
		for _, c := range columns[t] {
			switch {
			case !strings.EqualFold(c.charset, "latin1") || c.generated:
			case !sendable(c.name):
				out = append(out, latin1Unsent(t, c.name))
			default:
				targets[t] = append(targets[t], c.name)
			}
		}
	}
	if len(targets) == 0 {
		return out, nil
	}
	keys, err := s.listUniqueKeys(ctx)
	if err != nil {
		return nil, err
	}
	tags, err := s.MaskTags(ctx, []string{s.name})
	if err != nil {
		return nil, err
	}
	tagged := map[string]map[string]bool{}
	for _, t := range tags {
		if tagged[t.Table] == nil {
			tagged[t.Table] = map[string]bool{}
		}
		tagged[t.Table][t.Column] = true
	}
	for _, t := range tables {
		if len(targets[t]) == 0 {
			continue
		}
		key := shownKey(chooseKey(keys[t], columns[t]), columns[t], targets[t], tagged[t])
		tallies, err := s.scanLatin1(ctx, t, key, targets[t])
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t), err)
		}
		for i, c := range targets[t] {
			if f, ok := latin1Finding(latin1Column{db: s.name, table: t, column: c}, tallies[i], opt, s.version); ok {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// scanLatin1 runs latin1Query and returns one tally for each of targets. With key
// (see shownKey) the rows come in the order of the dump and are named as rowName
// names them.
func (s *Snapshot) scanLatin1(ctx context.Context, table string, key []columnRow, targets []string) ([]latin1Tally, error) {
	ti := TableInfo{Name: table}
	var keyItems, orderBy string
	if len(key) > 0 {
		for _, c := range key {
			ti.OrderBy = append(ti.OrderBy, c.name)
		}
		var err error
		if ti.Columns, err = s.tableColumns(ctx, table, key); err != nil {
			return nil, err
		}
		if orderBy, err = orderByClause(ti.OrderBy, keyTypes(ti.OrderBy, key)); err != nil {
			return nil, err
		}
		keyItems = selectList(ti.Columns)
	}
	rows, err := s.conn.QueryContext(ctx, s.latin1Query(table, keyItems, targets, orderBy))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	// As in eachRowOf: a key column whose character set has unassigned codes is
	// followed by the item with its original bytes.
	n := len(targets)
	for _, c := range ti.Columns {
		n++
		if hasUnassignedCodes(c.CharacterSet) {
			n++
		}
	}
	raw := make([]sql.RawBytes, n)
	dest := make([]any, n)
	for i := range raw {
		dest[i] = &raw[i]
	}
	values := raw[n-len(targets):]
	tallies := make([]latin1Tally, len(targets))
	row := make([]sqlvalue.Value, len(ti.Columns))
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		// The name is built only for a row that a list takes.
		name := ""
		for i, v := range values {
			keys := tallies[i].add(v)
			if keys == nil || len(key) == 0 {
				continue
			}
			if name == "" {
				if name, err = latin1RowName(ti, raw, row); err != nil {
					return nil, err
				}
			}
			*keys = append(*keys, name)
		}
	}
	return tallies, rows.Err()
}

// latin1RowName names the row read into raw by the key columns of t, which come
// first in it. row is the buffer for their values, one for each column of t.
func latin1RowName(t TableInfo, raw []sql.RawBytes, row []sqlvalue.Value) (string, error) {
	pos := 0
	for i, c := range t.Columns {
		b := raw[pos]
		pos++
		var orig sql.RawBytes
		if hasUnassignedCodes(c.CharacterSet) {
			orig = raw[pos]
			pos++
		}
		v, err := cellValue(t.Name, c, b, orig)
		if err != nil {
			return "", err
		}
		row[i] = v
	}
	// Escaped here, so that no output format holds the bytes as they are.
	return finding.Escape(rowName(t, row, 0)), nil
}
