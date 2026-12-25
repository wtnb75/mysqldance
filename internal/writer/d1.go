package writer

import (
	"errors"
	"io"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
)

// D1 writes SQL for Cloudflare D1: the SQLite output as one file per database,
// named `<db>.d1.sql`, with PRAGMA defer_foreign_keys=on on top and without
// BEGIN, COMMIT or PRAGMA foreign_keys (design 24.2, B-076, B-258).
//
// The dump joins the schema and the data of every table into that one file in
// table-name order; a lone file restores in one `wrangler d1 execute --file`,
// which D1 rejects with BEGIN and COMMIT and checks foreign keys in at once.
// A row that cannot fit in one INSERT statement under the 100,000-byte limit
// of D1 is an error: it is not dropped silently.
type D1 struct {
	SQLite
}

// NewD1 returns a Cloudflare D1 writer. opt controls the INSERT statements;
// with --target d1 the statement is cut before a row that would reach the
// smaller of opt.MaxInsertBytes and D1's 100,000-byte limit.
func NewD1(opt datafile.Options) *D1 { return &D1{SQLite{data: opt}} }

// WithReplaceUnmappable sets --replace-unmappable, as SQLite.WithReplaceUnmappable.
func (d *D1) WithReplaceUnmappable(replace bool) *D1 {
	d.replace = replace
	return d
}

// SingleFileSuffix implements SingleFile.
func (d *D1) SingleFileSuffix() string { return ".d1.sql" }

// WriteSchema implements Writer. The schema is the SQLite schema, after
// PRAGMA defer_foreign_keys=on.
func (d *D1) WriteSchema(w io.Writer, sc Schema) error {
	return writeSQLiteSchema(w, d.mark, d1Pragma, sc)
}

// NewRowWriter implements Writer. The file of a table holds only the INSERT
// statements: the header (the PRAGMA, the masked-output mark and the schema)
// is written once with the schema, and the rows of every table follow in
// table-name order (design 24.2, 24.4).
func (d *D1) NewRowWriter(db string, t source.TableInfo, open OpenFile) (RowWriter, error) {
	if d.data.RowsPerFile != 0 {
		return nil, errors.New("--rows-per-file cannot be used with --target d1")
	}
	opt := d.data
	if opt.MaxInsertBytes <= 0 || opt.MaxInsertBytes > d1MaxInsertBytes {
		opt.MaxInsertBytes = d1MaxInsertBytes
	}
	opt.CutBeforeRow = true
	return newSQLiteRowWriter("d1", "", "", opt, opt.MaxInsertBytes, db, t, open, d.replace)
}
