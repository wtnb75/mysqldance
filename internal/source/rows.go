package source

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"mysqldance/internal/extsort"
	"mysqldance/internal/latin1"
	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// Rows returns the rows of t as typed values, one []sqlvalue.Value per row in
// t.Columns order, collected from EachRow. It holds every row in memory; dump
// uses EachRow instead.
func (s *Snapshot) Rows(ctx context.Context, t TableInfo) ([][]sqlvalue.Value, error) {
	var out [][]sqlvalue.Value
	err := s.EachRow(ctx, t, func(row []sqlvalue.Value) error {
		out = append(out, row)
		return nil
	})
	return out, err
}

// EachRow calls fn with each row of t in output order, one []sqlvalue.Value per
// row in t.Columns order. With a key the server orders the rows and they are
// passed on as they arrive, so memory does not grow with the table; otherwise
// all rows are read first and sorted by their MySQL literals joined with commas,
// in byte order: in memory, or, with Config.SortFile, through scratch files
// once the rows held reach its limit (all rows are read before the first is
// passed on either way). fn owns the row it is given. If fn fails, the
// read stops and EachRow returns its error. A read that ends early (a lost
// connection, a canceled context) is an error too, never a short table.
// t must come from Tables for the database currently selected by Use.
func (s *Snapshot) EachRow(ctx context.Context, t TableInfo, fn func(row []sqlvalue.Value) error) (err error) {
	// A read that breaks midway (the driver's "invalid connection") may be the
	// read timeout. Only an error that wraps the driver's one gets the hint, so
	// an error of fn passes through unless it wraps that error.
	defer func() { err = s.hint(err) }()
	query, err := s.rowsQuery(t)
	if err != nil {
		return fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
	}

	// No query arguments: the text protocol delivers values as the server
	// formats them, and sql.RawBytes keeps them unconverted.
	rows, err := s.conn.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	// Closing after an early return reads the rest of the result off the wire:
	// the abort lasts up to one table scan, but the connection (and its snapshot)
	// stays usable (review ledger R-084).
	defer func() { _ = rows.Close() }()
	return s.eachRowOf(rows, t, fn)
}

// rowsQuery returns the query that reads the rows of t. The server orders them by
// the key, except for a table whose key is transformed (t.Reorder): its rows are
// sorted by the new key after the read, so the server need not order them.
func (s *Snapshot) rowsQuery(t TableInfo) (string, error) {
	var orderBy string
	if len(t.Reorder) == 0 {
		var err error
		if orderBy, err = orderByClause(t.OrderBy, t.OrderByTypes); err != nil {
			return "", err
		}
	}
	limit := ""
	if t.Limit > 0 && orderBy != "" {
		limit = " LIMIT " + strconv.Itoa(t.Limit)
	}
	where := ""
	if t.Where != "" {
		where = " WHERE (" + t.Where + ")"
	}
	return "SELECT " + selectList(t.Columns) + " FROM " + s.qualified(t.Name) + where + orderBy + limit, nil
}

// rowScanner is what eachRowOf reads rows from: a *sql.Rows, or a fake in tests.
type rowScanner interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

// eachRowOf is the part of EachRow after the query: it types the rows, applies
// t.Mask, and orders and passes them on.
func (s *Snapshot) eachRowOf(rows rowScanner, t TableInfo, fn func(row []sqlvalue.Value) error) (err error) {
	layout := newCellLayout(t.Columns)
	raw, cell, dest := layout.raw, layout.cell, layout.dest

	// The sorter of each unique index and the one that orders a table without a key
	// share the memory budget (without a check the one sorter has all of it).
	memory := s.sortMemory / int64(len(t.Unique)+1)
	var uniq *uniqueChecker
	if len(t.Unique) > 0 {
		uniq = newUniqueChecker(t.Unique, memory, s.sortFile)
		defer func() { err = errors.Join(err, uniq.close()) }()
	}
	emit := fn
	var srt *extsort.Sorter
	if len(t.OrderBy) == 0 || len(t.Reorder) > 0 {
		// A table without a key is ordered by the text of its rows. Each row is
		// added to a sorter (which spills to scratch files with Config.SortFile)
		// and played back in order after the read. Rendering the literals here and
		// again in the writer is accepted (review ledger R-045).
		//
		// A table whose key the mask changed (t.Reorder) goes through the sorter the
		// same way, but by its new key: the server read it in no order, and the
		// masked rows are all the sorter ever holds. The key has no ties: a
		// collision of the new key is an error before the first row is passed on.
		srt = extsort.New(memory, s.sortFile)
		defer func() { err = errors.Join(err, srt.Close()) }()
		var key, val []byte
		emit = func(row []sqlvalue.Value) error {
			if len(t.Reorder) > 0 {
				var err error
				if key, err = appendOrderKey(key[:0], t.Reorder, row); err != nil {
					return fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
				}
			} else {
				key = appendSortKey(key[:0], row)
			}
			val = encodeRow(val[:0], t.Columns, row)
			return srt.Add(key, val)
		}
	}
	rowNo := 0
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		rowNo++
		row := make([]sqlvalue.Value, len(t.Columns))
		// The first column read as text whose bytes cannot be decoded (B-126,
		// B-260), or -1, and its encoding and the decode error.
		badCol, badEnc, badErr := -1, latin1.Encoding(""), error(nil)
		for i, c := range t.Columns {
			b := raw[cell[i]]
			if enc := latin1.Encoding(c.Latin1Encoding); enc != "" && b != nil {
				dec, err := latin1.Decode(enc, b)
				if err != nil {
					if badCol < 0 {
						badCol, badEnc, badErr = i, enc, err
					}
					// rowName never shows a column read as text, so the cell is
					// not needed; the columns after it may be key columns.
					continue
				}
				b = dec
			}
			if row[i], err = cellValue(t.Name, c, b, layout.lost(i)); err != nil {
				return err
			}
		}
		if badCol >= 0 {
			// The value is not shown; the row is named by its key (see rowName).
			flag := t.Latin1Flag
			if flag == "" {
				flag = "--latin1-as"
			}
			return fmt.Errorf("table %s, column %s, %s: %v, but %s reads the column as %s",
				sqlvalue.QuoteIdent(t.Name), sqlvalue.QuoteIdent(t.Columns[badCol].Name), rowName(t, row, rowNo), badErr, flag, badEnc.Name())
		}
		// Before the sort, so that a row the sort holds (in memory or in a scratch
		// file) is already masked, and so is the order it is played back in.
		if t.Mask != nil {
			if err := t.Mask(row); err != nil {
				return fmt.Errorf("table %s: mask: %w", sqlvalue.QuoteIdent(t.Name), err)
			}
		}
		// After the mask: it is the masked rows that must stay unique.
		if uniq != nil {
			if err := uniq.add(row); err != nil {
				return fmt.Errorf("table %s: unique check: %w", sqlvalue.QuoteIdent(t.Name), err)
			}
		}
		if err := emit(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if uniq != nil {
		// A collision is known only after the last row; the rows already written are
		// staged files that a failed run discards (review ledger R-233).
		if err := uniq.verify(s.name, t.Name); err != nil {
			return err
		}
	}
	if srt == nil {
		return nil
	}
	return srt.Each(func(_, val []byte) error {
		row, err := decodeRow(t.Columns, val)
		if err != nil {
			return fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
		}
		return fn(row)
	})
}

// cellLayout is where the values of the columns are in a row of selectList: the
// query returns each column, and after a column whose character set has
// unassigned codes, the item of lostCheckSelect. check[i] is its position for
// column i, or -1.
type cellLayout struct {
	raw         []sql.RawBytes
	cell, check []int
	dest        []any
}

func newCellLayout(cols []sqlvalue.Column) cellLayout {
	raw := make([]sql.RawBytes, 0, len(cols)+2)
	l := cellLayout{cell: make([]int, len(cols)), check: make([]int, len(cols))}
	for i, c := range cols {
		l.cell[i] = len(raw)
		raw = append(raw, nil)
		l.check[i] = -1
		if hasUnassignedCodes(c.CharacterSet) {
			l.check[i] = len(raw)
			raw = append(raw, nil)
		}
	}
	l.raw, l.dest = raw, make([]any, len(raw))
	for i := range raw {
		l.dest[i] = &raw[i]
	}
	return l
}

// lost returns the item of lostCheckSelect of column i in the row read last, or
// nil for a column without it.
func (l cellLayout) lost(i int) sql.RawBytes {
	if at := l.check[i]; at >= 0 {
		return l.raw[at]
	}
	return nil
}

// ScanRows calls fn with each row of t, typed as EachRow types it, in the order
// the server sends them: no ORDER BY and no sort, for a reader that only looks at
// every row (mysqldance check, C11). No mask is applied.
func (s *Snapshot) ScanRows(ctx context.Context, t TableInfo, fn func(row []sqlvalue.Value) error) (err error) {
	defer func() { err = s.hint(err) }()
	rows, err := s.conn.QueryContext(ctx, "SELECT "+selectList(t.Columns)+" FROM "+s.qualified(t.Name))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	layout := newCellLayout(t.Columns)
	for rows.Next() {
		if err := rows.Scan(layout.dest...); err != nil {
			return err
		}
		row := make([]sqlvalue.Value, len(t.Columns))
		for i, c := range t.Columns {
			if row[i], err = cellValue(t.Name, c, layout.raw[layout.cell[i]], layout.lost(i)); err != nil {
				return err
			}
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// cellValue is the value of column c of table from b, its item of selectList,
// and lost, its item of lostCheckSelect (nil where there is none, and where the
// value needs no original bytes).
func cellValue(table string, c sqlvalue.Column, b, lost sql.RawBytes) (sqlvalue.Value, error) {
	var zero sqlvalue.Value
	if b != nil && sqlvalue.IsFloat(c.TypeName) {
		exact, err := sqlvalue.ExactFloat(b)
		if err != nil {
			return zero, fmt.Errorf("table %s, column %s: %w", sqlvalue.QuoteIdent(table),
				sqlvalue.QuoteIdent(c.Name), err)
		}
		b = exact
	}
	// A value the character set could not give back in utf8mb4 also gets its
	// original bytes (B-233). The value itself stays what the server converted,
	// so the output does not change.
	if b != nil && lost != nil {
		// No HEX: it is larger than max_allowed_packet (B-278). Whether that stops
		// the run is up to the writer.
		if string(lost) == noHexMark {
			return sqlvalue.NewValueWithLostOriginal(c.TypeName, b, c.CharacterSet), nil
		}
		bytes, err := hex.DecodeString(string(lost))
		if err != nil {
			// The text itself is not shown: it is the value.
			return zero, fmt.Errorf("table %s, column %s: the original bytes of a value are not hex",
				sqlvalue.QuoteIdent(table), sqlvalue.QuoteIdent(c.Name))
		}
		return sqlvalue.NewValueWithOriginal(c.TypeName, b, c.CharacterSet, bytes), nil
	}
	return sqlvalue.NewValue(c.TypeName, b, b == nil), nil
}

// rowName names a row for an error: by the values of the key columns that are
// read (`id`=7, or `a`=1, `b`=2), else by its position in the read ("row 3").
// A key with a column read as text by --latin1-as (or its alias
// --latin1-as-utf8) is not shown: that column may be the one whose value does
// not decode, and the message never holds a value of it. With a mask the key is
// not shown either: the error comes before the mask, and the rules may be there
// to keep the key out of logs.
func rowName(t TableInfo, row []sqlvalue.Value, rowNo int) string {
	if t.Mask != nil {
		return fmt.Sprintf("row %d", rowNo)
	}
	var parts []string
	for _, k := range t.OrderBy {
		for i, c := range t.Columns {
			if c.Name != k {
				continue
			}
			if c.Latin1Encoding != "" {
				return fmt.Sprintf("row %d", rowNo)
			}
			parts = append(parts, sqlvalue.QuoteIdent(k)+"="+row[i].Literal())
			break
		}
	}
	if len(parts) == 0 || len(parts) != len(t.OrderBy) {
		return fmt.Sprintf("row %d", rowNo)
	}
	return "key " + strings.Join(parts, ", ")
}

// orderByClause returns the ORDER BY clause (with a leading space) for the
// key columns whose DATA_TYPEs are types, or "" for no key. It fails when a
// key column has no type: guessing would sort a string key by collation and
// make the output order depend on it.
func orderByClause(key, types []string) (string, error) {
	if len(key) == 0 {
		return "", nil
	}
	if len(types) != len(key) {
		return "", fmt.Errorf("key has %d columns but %d types", len(key), len(types))
	}
	terms := make([]string, len(key))
	for i, c := range key {
		if types[i] == "" {
			return "", fmt.Errorf("key column %s has no data type", sqlvalue.QuoteIdent(c))
		}
		terms[i] = sqlvalue.QuoteIdent(c)
		// The string types are compared as binary, so collations cannot change the
		// order (mask.KeyKindOf lists them and says why that is safe).
		if mask.KeyKindOf(types[i]) == mask.KeyString {
			terms[i] = "CAST(" + terms[i] + " AS BINARY)"
		}
	}
	return " ORDER BY " + strings.Join(terms, ", "), nil
}

func (s *Snapshot) qualified(name string) string {
	return sqlvalue.QuoteIdent(s.name) + "." + sqlvalue.QuoteIdent(name)
}

// selectList returns the select list that reads cols. The text protocol prints
// a FLOAT with 6 significant digits, which loses bits, so a FLOAT is read as
// `col * 1e0`: its exact value as a DOUBLE, which keeps -0 too (B-059). It does
// not use CAST(... AS DOUBLE), which MySQL 5.7 and 8.0 before 8.0.17 lack.
// EachRow turns that text back into the FLOAT's own notation.
//
// A column whose character set has unassigned codes (hasUnassignedCodes) is
// followed by lostCheckSelect: the original bytes of a value utf8mb4 cannot give
// back (B-233), noHexMark when the server gives no HEX for them (B-278), and
// NULL for the others. The item has no
// alias: EachRow reads the items by position, and an alias that equalled a column
// name could be taken for it by the ORDER BY of rowsQuery.
func selectList(cols []sqlvalue.Column) string {
	q := make([]string, 0, len(cols)+2)
	for _, c := range cols {
		item := sqlvalue.QuoteIdent(c.Name)
		if sqlvalue.IsFloat(c.TypeName) {
			item += " * 1e0"
		}
		if c.Latin1Encoding != "" {
			// The bytes as stored, decoded in Go: the server would convert a
			// latin1 value to the connection's character set (B-126, B-260).
			item = "CAST(" + item + " AS BINARY)"
		}
		q = append(q, item)
		if hasUnassignedCodes(c.CharacterSet) {
			q = append(q, lostCheckSelect(c))
		}
	}
	return strings.Join(q, ", ")
}

func columnList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = sqlvalue.QuoteIdent(n)
	}
	return strings.Join(q, ", ")
}
