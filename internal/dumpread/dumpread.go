// Package dumpread reads the SQL files that mysqldance writes with --target mysql
// as the input of a scan (B-193): the CREATE TABLE statements of the schema files
// give the columns, and the INSERT statements of the data files give the values.
// It reads nothing else: not the output of mysqldump, and not the files of
// another target.
//
// An error names a file and a line, never a value: a dump can hold the very
// values that a scan looks for.
package dumpread

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
)

// Reader serves the tables and the rows of a directory of dump files. It
// satisfies the Reader of package scanrun.
type Reader struct {
	log *slog.Logger
	dbs map[string]*database
	cur *database
}

type database struct {
	name   string
	tables []*table // by name
	byName map[string]*table
}

// Open indexes the dump files in dir: every schema file is read (it is small),
// and every data file only up to its first INSERT, to learn which table it holds.
// A compressed file (".gz") is read through gzip. The files of the other kinds
// (routines, views, triggers, events), and files that are not dump files, are not
// read.
func Open(dir string, log *slog.Logger) (*Reader, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("--dump-dir: %w", err)
	}
	r := &Reader{log: log, dbs: map[string]*database{}}
	var schemas, data, jsonl []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		p, ok := naming.ParseFile(strings.TrimSuffix(e.Name(), ".gz"))
		switch {
		case !ok:
		case p.Kind == naming.KindSchema:
			schemas = append(schemas, e.Name())
		case p.Kind == naming.KindData:
			data = append(data, e.Name())
		case p.Kind == naming.KindSchemaJSON || p.Kind == naming.KindDataJSONL:
			jsonl = append(jsonl, e.Name())
		}
	}
	if len(jsonl) > 0 {
		return nil, fmt.Errorf("--dump-dir: %s holds the JSON Lines output of a mysqldance dump (--format jsonl), which this command cannot read; it reads SQL dumps", dir)
	}
	if len(schemas) == 0 {
		return nil, fmt.Errorf("--dump-dir: %s holds no schema file of a mysqldance dump", dir)
	}
	for _, name := range schemas {
		if err := r.addSchema(filepath.Join(dir, name), name); err != nil {
			return nil, err
		}
	}
	for _, name := range data {
		if err := r.addData(filepath.Join(dir, name), name); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Reader) addSchema(path, name string) error {
	rc, err := openFile(path)
	if err != nil {
		return fmt.Errorf("file %s: %w", name, err)
	}
	text, err := io.ReadAll(rc)
	err = errors.Join(err, rc.Close())
	if err != nil {
		return fmt.Errorf("file %s: %w", name, err)
	}
	db, tables, err := parseSchema(string(text))
	if err != nil {
		return fmt.Errorf("file %s: %w", name, err)
	}
	if r.dbs[db] != nil {
		return fmt.Errorf("file %s: a second schema file of one database", name)
	}
	d := &database{name: db, byName: map[string]*table{}}
	for _, t := range tables {
		d.byName[t.name] = t
	}
	d.tables = tables
	slices.SortFunc(d.tables, func(a, b *table) int { return strings.Compare(a.name, b.name) })
	r.dbs[db] = d
	return nil
}

// addData learns the table of a data file. A file with no INSERT (a table without
// rows) holds nothing to scan.
func (r *Reader) addData(path, name string) error {
	var db, tbl string
	err := walkData(path, dataHandler{
		use: func(d string) error { db = d; return nil },
		insert: func(t string, _ []string) error {
			tbl = t
			return errStop
		},
	})
	if err != nil && !errors.Is(err, errStop) {
		return fmt.Errorf("file %s: %w", name, err)
	}
	if tbl == "" {
		return nil
	}
	d := r.dbs[db]
	if d == nil || d.byName[tbl] == nil {
		return fmt.Errorf("file %s: its table has no CREATE TABLE in a schema file of the directory", name)
	}
	t := d.byName[tbl]
	t.files = append(t.files, path)
	slices.Sort(t.files)
	return nil
}

// Databases returns the names of the databases of the dump, sorted.
func (r *Reader) Databases() []string {
	out := make([]string, 0, len(r.dbs))
	for n := range r.dbs {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Use selects the database whose tables are read next.
func (r *Reader) Use(_ context.Context, db string) error {
	d := r.dbs[db]
	if d == nil {
		return errors.New("not in the dump")
	}
	r.cur = d
	return nil
}

// Tables returns the tables of the selected database, sorted by name.
func (r *Reader) Tables(context.Context) ([]source.TableInfo, error) {
	out := make([]source.TableInfo, len(r.cur.tables))
	for i, t := range r.cur.tables {
		out[i] = t.info()
	}
	return out, nil
}

// Catalog returns what the masking rules are checked against, for the databases
// of dbs: the columns of every table, read from its CREATE TABLE. The keys and
// the foreign keys are not read, so a check that needs them is not made.
func (r *Reader) Catalog(dbs []string) (mask.Catalog, error) {
	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{}}
	for _, name := range dbs {
		d := r.dbs[name]
		if d == nil {
			return mask.Catalog{}, fmt.Errorf("database %q is not in the dump", name)
		}
		tables := make([]mask.CatalogTable, len(d.tables))
		for i, t := range d.tables {
			ct := mask.CatalogTable{Name: t.name}
			for _, c := range t.columns {
				ct.Columns = append(ct.Columns, c.cat)
			}
			tables[i] = ct
		}
		cat.Databases[name] = tables
	}
	return cat, nil
}

// EachCells reads the named columns of every row of a table. A sample is not
// supported: the choice of rows is the server's. The cells are valid until fn
// returns; a nil cell is NULL.
func (r *Reader) EachCells(ctx context.Context, tbl string, columns []string, sample source.Sample, fn func([]sql.RawBytes) error) error {
	if sample.Percent > 0 && sample.Percent < 100 {
		return errors.New("a sample of the rows is not supported for a dump")
	}
	t := r.cur.byName[tbl]
	if t == nil {
		return errors.New("not in the dump")
	}
	for _, c := range columns {
		if _, ok := t.column(c); !ok {
			return fmt.Errorf("column %q is not in the table", c)
		}
	}
	cells := make([]sql.RawBytes, len(columns))
	for _, path := range t.files {
		var pos []int // the place of each wanted column in a row of the statement
		var width int
		h := dataHandler{
			use: func(d string) error {
				if d != r.cur.name {
					return errors.New("the file is of another database than its schema file")
				}
				return nil
			},
			insert: func(name string, cols []string) error {
				if name != t.name {
					return errors.New("the file holds the rows of more than one table")
				}
				if cols == nil {
					cols = t.implicitColumns()
				}
				for _, c := range cols {
					if col, ok := t.column(c); !ok || col.cat.Generated {
						return errors.New("an INSERT names a column that the table does not store")
					}
				}
				width = len(cols)
				pos = pos[:0]
				for _, want := range columns {
					i := slices.Index(cols, want)
					if i < 0 {
						return errors.New("an INSERT does not give every column")
					}
					pos = append(pos, i)
				}
				return nil
			},
			row: func(vals [][]byte) error {
				if len(vals) != width {
					return fmt.Errorf("a row has %d values, its INSERT gives %d columns", len(vals), width)
				}
				for i, p := range pos {
					cells[i] = vals[p]
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				return fn(cells)
			},
		}
		if err := walkData(path, h); err != nil {
			return fmt.Errorf("file %s: %w", filepath.Base(path), err)
		}
	}
	return nil
}

type dataHandler struct {
	use    func(db string) error
	insert func(table string, columns []string) error
	row    func(vals [][]byte) error
}

// errStop ends a walk early and without a failure.
var errStop = errors.New("stop")

// lineError says where in a file an error is, without a value.
type lineError struct {
	line int
	err  error
}

func (e *lineError) Error() string { return fmt.Sprintf("line %d: %v", e.line, e.err) }
func (e *lineError) Unwrap() error { return e.err }

// walkData reads a data file line by line: the header, the USE statement, the
// INSERT statements and their rows, and the lines of the transaction around
// them (a file written with --no-transaction has none). A line that is none of these is an error.
func walkData(path string, h dataHandler) (err error) {
	rc, err := openFile(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rc.Close()) }()
	br := bufio.NewReaderSize(rc, 1<<16)
	open := false // an INSERT has been read and its last row has not yet ended with ";"
	var vals [][]byte
	for n := 1; ; n++ {
		line, rerr := readLine(br)
		if rerr != nil && rerr != io.EOF {
			return rerr
		}
		if len(line) > 0 || rerr == nil {
			if e := handleLine(line, &open, &vals, h); e != nil {
				if errors.Is(e, errStop) {
					return e
				}
				return &lineError{line: n, err: e}
			}
		}
		if rerr == io.EOF {
			break
		}
	}
	if open {
		return errors.New("the file ends inside an INSERT statement")
	}
	return nil
}

// handleLine acts on one line of a data file.
func handleLine(line []byte, open *bool, vals *[][]byte, h dataHandler) error {
	switch {
	case len(line) == 0, bytes.HasPrefix(line, []byte("-- ")), bytes.HasPrefix(line, []byte("SET ")), bytes.HasPrefix(line, []byte(`\C `)):
		return nil
	case string(line) == "START TRANSACTION;", string(line) == "COMMIT;":
		if *open {
			return errors.New("a transaction starts or ends inside an INSERT statement")
		}
	case bytes.HasPrefix(line, []byte("USE ")):
		name, rest, ok := parseIdent(string(line[4:]))
		if !ok || rest != ";" {
			return errors.New("cannot read a USE statement")
		}
		if h.use != nil {
			return h.use(name)
		}
	case bytes.HasPrefix(line, []byte("INSERT INTO ")):
		if *open {
			return errors.New("an INSERT starts before the last one has ended")
		}
		table, cols, err := parseInsert(string(line))
		if err != nil {
			return err
		}
		*open = true
		if h.insert != nil {
			return h.insert(table, cols)
		}
	case line[0] == '(':
		if !*open {
			return errors.New("a row is outside an INSERT statement")
		}
		v, end, err := parseRow(line, *vals)
		if err != nil {
			return err
		}
		*vals = v
		if end == ';' {
			*open = false
		}
		if h.row != nil {
			return h.row(v)
		}
	default:
		return errors.New("a line is not a statement of a mysqldance data file")
	}
	return nil
}

// readLine reads one line without its newline. The error is io.EOF with the last
// line, if it has no newline.
func readLine(br *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		chunk, err := br.ReadSlice('\n')
		out = append(out, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == nil {
			return out[:len(out)-1], nil
		}
		return out, err
	}
}

// parseInsert reads "INSERT INTO `t` VALUES" or "INSERT INTO `t` (`a`, `b`) VALUES".
// The columns are nil for the first form.
func parseInsert(line string) (table string, columns []string, err error) {
	table, rest, ok := parseIdent(line[len("INSERT INTO "):])
	if !ok {
		return "", nil, errors.New("cannot read the table of an INSERT")
	}
	if rest == " VALUES" {
		return table, nil, nil
	}
	if !strings.HasPrefix(rest, " (") {
		return "", nil, errors.New("an INSERT is not of the form INSERT INTO t [(columns)] VALUES")
	}
	rest = rest[2:]
	columns = []string{}
	for {
		name, after, ok := parseIdent(rest)
		if !ok {
			return "", nil, errors.New("cannot read a column of an INSERT")
		}
		columns = append(columns, name)
		if strings.HasPrefix(after, ",") {
			rest = strings.TrimLeft(after[1:], " ")
			continue
		}
		if after == ") VALUES" {
			return table, columns, nil
		}
		return "", nil, errors.New("an INSERT is not of the form INSERT INTO t [(columns)] VALUES")
	}
}

type fileReader struct {
	io.Reader
	closers []io.Closer
}

func (f *fileReader) Close() error {
	var err error
	for _, c := range f.closers {
		err = errors.Join(err, c.Close())
	}
	return err
}

// openFile opens a dump file; a name ending in ".gz" is read through gzip.
func openFile(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".gz") {
		return f, nil
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("not a gzip file: %w", err)
	}
	return &fileReader{Reader: zr, closers: []io.Closer{zr, f}}, nil
}
