// Package maskpreview shows what masking rules do to the first rows of a table
// (B-192): the value of each column that has a rule before the rule and after it.
// It writes no file. Unlike every other output of mysqldance it shows values
// that are read from the server before the mask, so the caller must make sure
// that whoever reads the output may see them.
package maskpreview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"mysqldance/internal/mask"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// Cell is one column of one row: the value as the server holds it and the value
// the rules make of it, both as the literal a dump writes.
type Cell struct {
	// Column is DB.TABLE.COLUMN.
	Column        string
	Before, After string
}

// TablePreview is the rows shown of one table, as given to --table. Every row
// holds the cells of the columns that have a rule, in the order of the columns of
// the table.
type TablePreview struct {
	Table string
	Rows  [][]Cell
}

// Reader is what Preview reads from: a *source.Snapshot, or a fake in tests.
type Reader interface {
	// Use selects the database whose tables are read next.
	Use(ctx context.Context, db string) error
	// Tables returns the base tables of the selected database.
	Tables(ctx context.Context) ([]source.TableInfo, error)
	// EachRow reads the rows of a table in the order of a dump.
	EachRow(ctx context.Context, t source.TableInfo, fn func(row []sqlvalue.Value) error) error
}

// errEnough stops a read that has the rows it needs.
var errEnough = errors.New("enough rows")

// Preview reads the first rows of each table of specs (DB.TABLE) in the order a
// dump reads them, applies the transforms of plan to a copy, and returns the
// columns that have a transform. The transforms are the ones of the dump
// (mask.Plan.Table), so a value is what the dump writes. An error never holds a
// value: a table that does not exist, or that no rule changes a value of, is an
// error and not an empty preview.
//
// A table without a key, and a table whose key a rule changes, are read in full
// by the reader and sorted by it, as a dump does for its own order; with a key
// the server stops after rows rows.
func Preview(ctx context.Context, r Reader, plan *mask.Plan, specs []string, rows int) ([]TablePreview, error) {
	if rows < 1 {
		return nil, fmt.Errorf("the number of rows must be at least 1, not %d", rows)
	}
	seen := map[string]bool{}
	var out []TablePreview
	for _, spec := range specs {
		db, table, err := source.SplitTableSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("--table: %w", err)
		}
		if seen[spec] {
			return nil, fmt.Errorf("--table: %s is given twice", spec)
		}
		seen[spec] = true
		tp, err := previewTable(ctx, r, plan, db, table, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tp)
	}
	return out, nil
}

func previewTable(ctx context.Context, r Reader, plan *mask.Plan, db, table string, rows int) (TablePreview, error) {
	spec := db + "." + table
	if err := r.Use(ctx, db); err != nil {
		return TablePreview{}, fmt.Errorf("table %s: cannot use its database: %w", spec, err)
	}
	tables, err := r.Tables(ctx)
	if err != nil {
		return TablePreview{}, fmt.Errorf("table %s: %w", spec, err)
	}
	var t source.TableInfo
	found := false
	for _, c := range tables {
		if c.Name == table || (!found && strings.EqualFold(c.Name, table)) {
			t, found = c, true
			if c.Name == table {
				break
			}
		}
	}
	if !found {
		return TablePreview{}, fmt.Errorf("table %s does not exist (or is a view)", spec)
	}
	apply, err := plan.Table(db, t.Name, t.Columns)
	if err != nil {
		return TablePreview{}, fmt.Errorf("table %s: %w", spec, err)
	}
	var shown []int
	for _, u := range plan.Usage() {
		if u.DB != db || u.Table != t.Name {
			continue
		}
		for i, c := range t.Columns {
			if strings.EqualFold(c.Name, u.Column) && !slices.Contains(shown, i) {
				shown = append(shown, i)
			}
		}
	}
	slices.Sort(shown)
	if apply == nil || len(shown) == 0 {
		return TablePreview{}, fmt.Errorf("no masking rule changes a value of %s (a keep rule and a quasi mark do not)", spec)
	}
	tp := TablePreview{Table: spec}
	// The reader does not mask (t.Mask stays nil): the copy is, and the key order is
	// that of the server's.
	t.Limit = rows
	err = r.EachRow(ctx, t, func(row []sqlvalue.Value) error {
		after := slices.Clone(row)
		if err := apply(after); err != nil {
			return fmt.Errorf("table %s: %w", spec, err)
		}
		cells := make([]Cell, len(shown))
		for i, idx := range shown {
			cells[i] = Cell{
				Column: spec + "." + t.Columns[idx].Name,
				Before: row[idx].OutputLiteral(), After: after[idx].OutputLiteral(),
			}
		}
		tp.Rows = append(tp.Rows, cells)
		if len(tp.Rows) >= rows {
			return errEnough
		}
		return nil
	})
	if err != nil && !errors.Is(err, errEnough) {
		return TablePreview{}, fmt.Errorf("table %s: %w", spec, err)
	}
	return tp, nil
}

// Options is what Execute needs.
type Options struct {
	Source source.Config
	// Tables are the tables to show, as DB.TABLE.
	Tables []string
	// Rows is how many rows of each table to show.
	Rows  int
	Rules *mask.Rules
	// Salt is the salt of the transforms that need one, or nil.
	Salt *mask.Salt
	Log  *slog.Logger
}

// Execute reads the tables in one snapshot, as a dump would, and returns what
// Preview returns. The rules are checked against the catalog of the databases of
// the tables and of the rules, as a dump checks them.
func Execute(ctx context.Context, opt Options) (_ []TablePreview, err error) {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	var dbs []string
	for _, spec := range opt.Tables {
		db, _, err := source.SplitTableSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("--table: %w", err)
		}
		if !slices.Contains(dbs, db) {
			dbs = append(dbs, db)
		}
	}
	// A rule for another database is checked too, as in a dump, so it needs that
	// database in the catalog; the tables' own databases come first.
	var more []string
	for _, e := range opt.Rules.Entries {
		if !slices.Contains(dbs, e.Key.DB) && !slices.Contains(more, e.Key.DB) {
			more = append(more, e.Key.DB)
		}
	}
	slices.Sort(more)
	dbs = append(dbs, more...)
	cfg := opt.Source
	cfg.Log = opt.Log
	snap, err := source.Open(ctx, cfg, dbs...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, snap.Close()) }()
	cat, err := snap.MaskCatalog(ctx, dbs)
	if err != nil {
		return nil, err
	}
	plan, err := opt.Rules.Resolve(cat, mask.DefaultRegistry(), opt.Salt)
	if err != nil {
		return nil, fmt.Errorf("mask rules: %w", err)
	}
	return Preview(ctx, snapshotReader{snap}, plan, opt.Tables, opt.Rows)
}

// snapshotReader adapts a Snapshot to Reader.
type snapshotReader struct{ snap *source.Snapshot }

func (r snapshotReader) Use(ctx context.Context, db string) error { return r.snap.Use(ctx, db) }

func (r snapshotReader) Tables(ctx context.Context) ([]source.TableInfo, error) {
	tables, _, err := r.snap.Tables(ctx)
	return tables, err
}

func (r snapshotReader) EachRow(ctx context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	return r.snap.EachRow(ctx, t, fn)
}

// Write writes the previews: for each table, a line "# DB.TABLE row N" before the
// cells of each row, then one line per cell, COLUMN, before and after separated
// by a tab. A table with no rows says so. A control character of a value is
// written as an escape (\x1b, \t), so that the text cannot move the cursor or
// change the terminal, and a line is always one cell.
func Write(w io.Writer, previews []TablePreview) error {
	for i, tp := range previews {
		if i > 0 {
			if _, err := io.WriteString(w, "\n"); err != nil {
				return err
			}
		}
		if len(tp.Rows) == 0 {
			if _, err := fmt.Fprintf(w, "# %s: no rows\n", tp.Table); err != nil {
				return err
			}
			continue
		}
		for n, row := range tp.Rows {
			if _, err := fmt.Fprintf(w, "# %s row %d\n", tp.Table, n+1); err != nil {
				return err
			}
			for _, c := range row {
				if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", escape(c.Column), escape(c.Before), escape(c.After)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// escape writes a control character (and a character that is not valid UTF-8) of
// s as \xNN or \u{...}, and keeps everything else.
func escape(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == unicode.ReplacementChar && !strings.HasPrefix(s[i:], string(unicode.ReplacementChar)):
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, `\u{%x}`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
