package dump

import (
	"bytes"
	"cmp"
	"compress/gzip"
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
	// Kind is the kind of the unit's files. For naming.KindData and
	// naming.KindDataJSONL the unit is all the files of one table.
	Kind naming.Kind
	// Table is the table part of the file names of a data unit, as the names
	// spell it (escaped, and possibly shortened). For a file whose name has no
	// known form it is the file name. Empty for the other kinds.
	Table  string
	Status UnitStatus
	// Added and Removed count rows for a data unit (for KindDataJSONL one line
	// is one row) and lines for the others.
	Added, Removed int64
	// Exact is false when a difference was wider than the search window of
	// summary.Compare: the counts are then an overstatement (design 15.4). It is
	// also false for an Unread unit.
	Exact bool
	// Unread marks a compressed file that cannot be decompressed: it is not
	// read, so both counts are 0 and say nothing.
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

// unitKey identifies a unit across the earlier and this dump. db and table are
// the keys of groupUnits (nameKey of the escaped names; the file name for an
// unparsed unit), not spellings, so the shortened and unshortened spellings of
// a name pair (B-297).
type unitKey struct {
	db    string
	kind  naming.Kind
	table string
}

func keyOf(u fileUnit) unitKey { return unitKey{u.dbKey, u.Kind, u.tableKey} }

// sideKind says which side of the comparison a file is on.
type sideKind int

const (
	sideBefore sideKind = iota
	sideAfter
)

// fileRef is a file of a unit and the path it is read from.
type fileRef struct {
	name string
	path string
	side sideKind
}

func beforeRefs(names []string, dir string) []fileRef {
	out := make([]fileRef, len(names))
	for i, n := range names {
		out[i] = fileRef{name: n, path: filepath.Join(dir, n), side: sideBefore}
	}
	return out
}

func afterRefs(names []string, tmpOf map[string]string) []fileRef {
	out := make([]fileRef, len(names))
	for i, n := range names {
		out[i] = fileRef{name: n, path: tmpOf[n], side: sideAfter}
	}
	return out
}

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

	// A .gz that cannot be decompressed does not fail the comparison: the file
	// is taken out of its unit and reported as unparsed, as it was before
	// compressed files were read (B-263).
	type unparsedFile struct{ before, after bool }
	unreadFiles := map[string]*unparsedFile{}
	markUnread := func(name string, side sideKind) {
		u := unreadFiles[name]
		if u == nil {
			u = &unparsedFile{}
			unreadFiles[name] = u
		}
		if side == sideBefore {
			u.before = true
		} else {
			u.after = true
		}
	}

	var out []UnitSummary
	for _, k := range keys {
		p := pairs[k]
		var beforeNames, afterNames []string
		if p.before != nil {
			beforeNames = slices.Clone(p.before.Files)
		}
		if p.after != nil {
			afterNames = slices.Clone(p.after.Files)
		}
		for len(beforeNames) > 0 || len(afterNames) > 0 {
			// The unit shows the table spelling of this run, or of the earlier
			// dump when this run does not write the unit (B-297).
			table := ""
			switch {
			case p.after != nil && len(afterNames) > 0:
				table = p.after.Table
			case p.before != nil:
				table = p.before.Table
			}
			u, err := summarizeUnit(ctx, db, k, table, beforeRefs(beforeNames, dir), afterRefs(afterNames, tmpOf))
			if err != nil {
				var ge *gzipError
				if !errors.As(err, &ge) {
					return nil, err
				}
				var ok bool
				if ge.side == sideBefore {
					beforeNames, ok = removeName(beforeNames, ge.name)
				} else {
					afterNames, ok = removeName(afterNames, ge.name)
				}
				if !ok {
					return nil, err
				}
				markUnread(ge.name, ge.side)
				continue
			}
			out = append(out, u)
			break
		}
	}
	if len(unreadFiles) == 0 {
		return out, nil
	}
	names := make([]string, 0, len(unreadFiles))
	for n := range unreadFiles {
		names = append(names, n)
	}
	slices.Sort(names)
	tail := len(out)
	for i, u := range out {
		if u.Kind == kindUnparsed {
			tail = i
			break
		}
	}
	for _, n := range names {
		f := unreadFiles[n]
		u := UnitSummary{DB: db, Kind: kindUnparsed, Table: n, Unread: true}
		if f.before {
			u.FilesBefore = 1
		}
		if f.after {
			u.FilesAfter = 1
		}
		switch {
		case f.before && f.after:
			u.Status = StatusChanged
		case f.before:
			u.Status = StatusRemoved
		default:
			u.Status = StatusAdded
		}
		out = append(out, u)
	}
	slices.SortStableFunc(out[tail:], func(a, b UnitSummary) int {
		return cmp.Compare(a.Table, b.Table)
	})
	return out, nil
}

func removeName(names []string, want string) ([]string, bool) {
	i := slices.Index(names, want)
	if i < 0 {
		return names, false
	}
	return slices.Delete(names, i, i+1), true
}

func summarizeUnit(ctx context.Context, db string, k unitKey, table string, before, after []fileRef) (UnitSummary, error) {
	u := UnitSummary{DB: db, Kind: k.kind, Table: table}
	u.FilesBefore, u.FilesAfter = len(before), len(after)
	switch {
	case len(before) == 0:
		u.Status = StatusAdded
	case len(after) == 0:
		u.Status = StatusRemoved
	default:
		same, err := sameFiles(ctx, before, after)
		if err != nil {
			return UnitSummary{}, err
		}
		u.Status = StatusChanged
		if same {
			u.Status = StatusUnchanged
		}
	}
	if u.Status == StatusUnchanged {
		u.Exact = true
		return u, nil
	}
	res, err := compareFiles(ctx, before, after, k.kind)
	if err != nil {
		return UnitSummary{}, err
	}
	u.Added, u.Removed, u.Exact = res.Added, res.Removed, res.Exact
	return u, nil
}

// compareFiles counts the lines of the files of a unit added and removed, the
// files of each side read in order as one stream. No path is an empty stream.
func compareFiles(ctx context.Context, before, after []fileRef, kind naming.Kind) (summary.Result, error) {
	br, ar := &chainReader{ctx: ctx, files: before}, &chainReader{ctx: ctx, files: after}
	// A JSON Lines row is one line that does not start with "(", so the Rows
	// mode must not count it (B-301).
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

// gzipError is a compressed file that cannot be decompressed. The summary does
// not fail the run for it: it reports the file as unparsed.
type gzipError struct {
	name string
	side sideKind
	err  error
}

func (e *gzipError) Error() string { return fmt.Sprintf("%s: %v", e.name, e.err) }
func (e *gzipError) Unwrap() error { return e.err }

// isIOError says whether err is a failure to read the file itself rather than
// gzip data that cannot be decoded.
func isIOError(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// gzipFile reads a compressed dump file and turns a decompression error into a
// gzipError naming the file.
type gzipFile struct {
	ref fileRef
	zr  *gzip.Reader
	f   *os.File
}

func (g *gzipFile) Read(p []byte) (int, error) {
	n, err := g.zr.Read(p)
	if err != nil && err != io.EOF && !isIOError(err) {
		return n, &gzipError{name: g.ref.name, side: g.ref.side, err: err}
	}
	return n, err
}

func (g *gzipFile) Close() error { return errors.Join(g.zr.Close(), g.f.Close()) }

// openDump opens a dump file; a ".gz" name is read through gzip, as
// internal/dumpread does.
func openDump(ref fileRef) (io.ReadCloser, error) {
	f, err := os.Open(ref.path)
	if err != nil {
		return nil, err
	}
	if !naming.IsCompressed(ref.name) {
		return f, nil
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		if isIOError(err) {
			return nil, err
		}
		return nil, &gzipError{name: ref.name, side: ref.side, err: fmt.Errorf("not a gzip file: %w", err)}
	}
	return &gzipFile{ref: ref, zr: zr, f: f}, nil
}

// sameFiles reports whether the files are the same in number, size and bytes,
// pair by pair (design 15.4, the fast path). Compressed files are compared by
// their decompressed bytes, not by their compressed bytes (B-263).
func sameFiles(ctx context.Context, a, b []fileRef) (bool, error) {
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

func sameFile(ctx context.Context, a, b fileRef) (same bool, err error) {
	fa, err := openDump(a)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, fa.Close()) }()
	fb, err := openDump(b)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, fb.Close()) }()
	if !naming.IsCompressed(a.name) && !naming.IsCompressed(b.name) {
		ia, err := os.Stat(a.path)
		if err != nil {
			return false, err
		}
		ib, err := os.Stat(b.path)
		if err != nil {
			return false, err
		}
		if ia.Size() != ib.Size() {
			return false, nil
		}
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
			if e == nil {
				continue
			}
			// A decompression error can wrap io.ErrUnexpectedEOF (a truncated
			// stream), so it must not pass for the end of the file.
			if _, ok := errors.AsType[*gzipError](e); ok {
				return false, e
			}
			if !errors.Is(e, io.EOF) && !errors.Is(e, io.ErrUnexpectedEOF) {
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
	files []fileRef
	cur   io.ReadCloser
}

func (c *chainReader) Read(p []byte) (int, error) {
	for {
		if err := c.ctx.Err(); err != nil {
			return 0, err
		}
		if c.cur == nil {
			if len(c.files) == 0 {
				return 0, io.EOF
			}
			f, err := openDump(c.files[0])
			if err != nil {
				return 0, err
			}
			c.cur, c.files = f, c.files[1:]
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
