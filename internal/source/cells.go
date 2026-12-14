package source

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// EachCells calls fn with the cells of the named columns of each row of a table
// of the current database, as the text the server returns (nil for NULL). It is
// the read of a scan: the rows are passed on in the order the server sends them
// and are never sorted, so nothing is held back and nothing goes to a scratch
// file (EachRow puts the rows of a table without a key through extsort, which
// writes them to a file once the memory is full). Only the named columns are
// selected, so memory does not grow with the table.
//
// The cells are valid until fn returns; fn must copy what it keeps. If fn fails,
// the read stops and EachCells returns its error. A read that ends early is an
// error, never a short table. The table must be one of Tables for the database
// currently selected by Use.
//
// A Sample with a Percent below 100 keeps only the rows whose hash falls in that
// share, chosen by the server (B-182); the zero Sample reads every row.
func (s *Snapshot) EachCells(ctx context.Context, table string, columns []string, sample Sample, fn func(cells []sql.RawBytes) error) (err error) {
	defer func() { err = s.hint(err) }()
	// No query arguments: the text protocol delivers the values as the server
	// formats them, and sql.RawBytes keeps them unconverted.
	rows, err := s.conn.QueryContext(ctx, cellsQuery(s.qualified(table), columns, sample))
	if err != nil {
		return err
	}
	// Closing after an early return reads the rest of the result off the wire,
	// but the connection (and its snapshot) stays usable.
	defer func() { _ = rows.Close() }()
	return s.eachCellsOf(rows, len(columns), fn)
}

// Sample says which rows of a table a scan reads (B-182). The zero value, and a
// Percent of 100, read every row.
type Sample struct {
	// Percent is the share of the rows to read, 1 to 100 (0 means every row).
	Percent int
	// By are the columns whose values decide whether a row is read: the same
	// values give the same choice, whatever the order or the server. It must not be
	// empty when Percent is below 100.
	By []string
}

// all reports whether every row is read.
func (m Sample) all() bool { return m.Percent <= 0 || m.Percent >= 100 || len(m.By) == 0 }

// condition returns the WHERE clause of the sample, or "" for every row. The
// columns are cast to binary and joined (a NULL is skipped by CONCAT_WS, so the
// result is never NULL and no row is lost to a NULL), so the choice does not
// depend on the collations of the columns. The server still reads every row to
// compute the hash: only the transfer shrinks.
func (m Sample) condition() string {
	if m.all() {
		return ""
	}
	terms := make([]string, len(m.By))
	for i, c := range m.By {
		terms[i] = "CAST(" + sqlvalue.QuoteIdent(c) + " AS BINARY)"
	}
	return " WHERE MOD(CRC32(CONCAT_WS(',', " + strings.Join(terms, ", ") + ")), 100) < " + strconv.Itoa(m.Percent)
}

// cellsQuery returns the statement that reads columns of a table. It has no
// ORDER BY: the order of the rows is of no use to a scan.
func cellsQuery(qualifiedTable string, columns []string, sample Sample) string {
	terms := make([]string, len(columns))
	for i, c := range columns {
		terms[i] = sqlvalue.QuoteIdent(c)
	}
	return "SELECT " + strings.Join(terms, ", ") + " FROM " + qualifiedTable + sample.condition()
}

// eachCellsOf is the part of EachCells after the query.
func (s *Snapshot) eachCellsOf(rows rowScanner, n int, fn func(cells []sql.RawBytes) error) error {
	cells := make([]sql.RawBytes, n)
	dest := make([]any, n)
	for i := range cells {
		dest[i] = &cells[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if err := fn(cells); err != nil {
			return err
		}
	}
	return rows.Err()
}
