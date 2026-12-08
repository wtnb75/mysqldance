package dump

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"mysqldance/internal/naming"
	"mysqldance/internal/summary"
)

// UnitStatus is how a unit of the dump differs from the earlier dump (design
// 15.2).
type UnitStatus string

const (
	// StatusAdded: the unit is not in the earlier dump and this run writes it.
	StatusAdded UnitStatus = "added"
	// StatusRemoved: the unit is in the earlier dump and this run does not write it.
	StatusRemoved UnitStatus = "removed"
	// StatusChanged: both have the unit and their bytes differ. The row counts
	// can still be 0: a table split into other parts has the same rows.
	StatusChanged UnitStatus = "changed"
	// StatusUnchanged: both have the unit and every file is byte for byte the same.
	StatusUnchanged UnitStatus = "unchanged"
)

// UnitSummary is the difference of one unit to the earlier dump. It holds names
// and counts only, never a value of a row (design 15.1).
type UnitSummary struct {
	// DB is the database name.
	DB string
	// Kind is the kind of the unit's files. For naming.KindData the unit is all
	// the files of one table.
	Kind naming.Kind
	// Table is the table part of the file names of a data unit, as the names
	// spell it (escaped, and possibly shortened). For a file whose name has no
	// known form it is the file name. Empty for the other kinds.
	Table  string
	Status UnitStatus
	// Added and Removed count rows for a data unit and lines for the others.
	Added, Removed int64
	// Exact is false when a difference was wider than the search window of
	// summary.Compare: the counts are then an overstatement (design 15.4). It is
	// also false for an Unread unit.
	Exact bool
	// Unread marks a compressed file of an earlier dump: it is not read, so both
	// counts are 0 and say nothing.
	Unread bool
	// FilesBefore and FilesAfter are the numbers of files of the unit in the
	// earlier dump and in this one.
	FilesBefore, FilesAfter int
}

// Summary is the difference of a dump to the dump it replaced. Units are in
// the order of the databases by name, then the kinds, then the first file name
// of the unit (that of this run when it writes the unit, else that of the
// earlier dump), so the order does not depend on --jobs or on the order of
// Options.DBs.
type Summary struct {
	Units []UnitSummary
}

// summarize compares the files staged by a run with the files of the earlier
// dump in dir, unit by unit. It only reads, and it must be called before the
// commit: afterwards the earlier files are gone. A staged file counts for a
// database when the database's plan owns its name, the files removeStale looks
// at, so the units are those the commit changes (design 15.6).
func summarize(ctx context.Context, dir string, dbs []string, plans map[string]*naming.Plan, files []stagedFile) (Summary, error) {
	names := slices.Clone(dbs)
	slices.Sort(names)
	names = slices.Compact(names)

	var sum Summary
	for _, db := range names {
		plan := plans[db]
		before, err := ownedUnits(dir, plan)
		if err != nil {
			return Summary{}, fmt.Errorf("database %q: %w", db, err)
		}
		tmpOf := map[string]string{} // final name -> staged path
		var afterNames []string
		for _, f := range files {
			if base := filepath.Base(f.final); plan.IsOwned(base) {
				tmpOf[base] = f.tmp
				afterNames = append(afterNames, base)
			}
		}
		units, err := summarizeDB(ctx, dir, db, before, groupUnits(afterNames), tmpOf)
		if err != nil {
			return Summary{}, fmt.Errorf("database %q: %w", db, err)
		}
		sum.Units = append(sum.Units, units...)
	}
	return sum, nil
}

type unitKey struct {
	db    string
	kind  naming.Kind
	table string
}

func keyOf(u fileUnit) unitKey { return unitKey{u.DB, u.Kind, u.Table} }

func summarizeDB(ctx context.Context, dir, db string, before, after []fileUnit, tmpOf map[string]string) ([]UnitSummary, error) {
	type pair struct{ before, after *fileUnit }
	pairs := map[unitKey]*pair{}
	var keys []unitKey
	get := func(k unitKey) *pair {
		p := pairs[k]
		if p == nil {
			p = &pair{}
			pairs[k] = p
			keys = append(keys, k)
		}
		return p
	}
	for i := range before {
		get(keyOf(before[i])).before = &before[i]
	}
	for i := range after {
		get(keyOf(after[i])).after = &after[i]
	}
	first := func(p *pair) string {
		if p.after != nil {
			return p.after.Files[0]
		}
		return p.before.Files[0]
	}
	slices.SortFunc(keys, func(a, b unitKey) int {
		pa, pb := pairs[a], pairs[b]
		return cmp.Or(cmp.Compare(unitRank[a.kind], unitRank[b.kind]), cmp.Compare(first(pa), first(pb)))
	})

	out := make([]UnitSummary, 0, len(keys))
	for _, k := range keys {
		p := pairs[k]
		u := UnitSummary{DB: db, Kind: k.kind, Table: k.table}
		var beforePaths, afterPaths []string
		if p.before != nil {
			beforePaths = unitPaths(p.before.Files, func(f string) string { return filepath.Join(dir, f) })
		}
		if p.after != nil {
			afterPaths = unitPaths(p.after.Files, func(f string) string { return tmpOf[f] })
		}
		u.FilesBefore, u.FilesAfter = len(beforePaths), len(afterPaths)
		switch {
		case p.before == nil:
			u.Status = StatusAdded
		case p.after == nil:
			u.Status = StatusRemoved
		default:
			same, err := sameFiles(ctx, beforePaths, afterPaths)
			if err != nil {
				return nil, err
			}
			u.Status = StatusChanged
			if same {
				u.Status = StatusUnchanged
			}
		}
		switch {
		case u.Status == StatusUnchanged:
			u.Exact = true
		case p.after == nil && slices.ContainsFunc(beforePaths, naming.IsCompressed):
			// Left by a --compress gzip run. Counting the lines of the compressed
			// bytes would say nothing about the rows, so nothing is counted.
			u.Unread = true
		default:
			res, err := compareFiles(ctx, beforePaths, afterPaths, k.kind)
			if err != nil {
				return nil, err
			}
			u.Added, u.Removed, u.Exact = res.Added, res.Removed, res.Exact
		}
		out = append(out, u)
	}
	return out, nil
}

// unitPaths maps the file names of a unit to the paths they are read from.
func unitPaths(files []string, path func(string) string) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = path(f)
	}
	return out
}

// compareFiles counts the lines of the files of a unit added and removed, the
// files of each side read in order as one stream. No path is an empty stream.
func compareFiles(ctx context.Context, before, after []string, kind naming.Kind) (summary.Result, error) {
	br, ar := &chainReader{ctx: ctx, paths: before}, &chainReader{ctx: ctx, paths: after}
	mode := summary.Lines
	if kind == naming.KindData {
		mode = summary.Rows
	}
	res, err := summary.Compare(br, ar, summary.Options{Mode: mode})
	if err = errors.Join(err, ar.Close(), br.Close()); err != nil {
		return summary.Result{}, err
	}
	return res, nil
}

// sameFiles reports whether the files are the same in number, size and bytes,
// pair by pair (design 15.4, the fast path).
func sameFiles(ctx context.Context, a, b []string) (bool, error) {
	if len(a) != len(b) {
		return false, nil
	}
	for i := range a {
		same, err := sameFile(ctx, a[i], b[i])
		if err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

func sameFile(ctx context.Context, a, b string) (same bool, err error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, fa.Close()) }()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, fb.Close()) }()
	ia, err := fa.Stat()
	if err != nil {
		return false, err
	}
	ib, err := fb.Stat()
	if err != nil {
		return false, err
	}
	if ia.Size() != ib.Size() {
		return false, nil
	}
	ra, rb := &ctxReader{ctx, fa}, &ctxReader{ctx, fb}
	bufA, bufB := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		na, errA := io.ReadFull(ra, bufA)
		nb, errB := io.ReadFull(rb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, ctx.Err()
		}
		for _, e := range []error{errA, errB} {
			if e != nil && !errors.Is(e, io.EOF) && !errors.Is(e, io.ErrUnexpectedEOF) {
				return false, e
			}
		}
		if errA != nil || errB != nil {
			// A short read ends the file; the sizes and the bytes were equal.
			return errA != nil && errB != nil, nil
		}
	}
}

// chainReader reads the files one after another as one stream. It holds one
// file open at a time, opened when the one before it is used up, so a table
// split into thousands of parts does not run the process out of descriptors.
// It stops once ctx is done. Close it when done: a read that stops early
// leaves a file open.
type chainReader struct {
	ctx   context.Context
	paths []string
	cur   *os.File
}

func (c *chainReader) Read(p []byte) (int, error) {
	for {
		if err := c.ctx.Err(); err != nil {
			return 0, err
		}
		if c.cur == nil {
			if len(c.paths) == 0 {
				return 0, io.EOF
			}
			f, err := os.Open(c.paths[0])
			if err != nil {
				return 0, err
			}
			c.cur, c.paths = f, c.paths[1:]
		}
		n, err := c.cur.Read(p)
		if err != io.EOF {
			return n, err
		}
		if cerr := c.Close(); cerr != nil {
			return n, cerr
		}
		if n > 0 {
			return n, nil
		}
	}
}

// Close closes the file being read, if any.
func (c *chainReader) Close() error {
	if c.cur == nil {
		return nil
	}
	err := c.cur.Close()
	c.cur = nil
	return err
}

// ctxReader stops reading once ctx is done, so a canceled run does not finish
// a comparison of a large table.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
