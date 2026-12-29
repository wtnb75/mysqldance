// Package scanrun scans the values of the columns of a database with the rules of
// package scan (B-177) and reports where it found something: the database, table,
// column and rule, and how many rows matched. It never reports, logs or returns
// a value, a part of one, or the position of a row.
package scanrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"mysqldance/internal/dumpread"
	"mysqldance/internal/mask"
	"mysqldance/internal/scan"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// maxPaths is how many distinct JSON paths one (column, rule) reports (B-178).
// More are reported as one finding with the path overPath.
const maxPaths = 100

// overPath is the Path of the finding that stands for the paths of a (column,
// rule) beyond maxPaths. It never starts with "$", as every real path does.
const overPath = mask.UnboundedPath

// Finding says that the rows of a column matched a rule: Rows is how many rows
// had a match (a row counts once however many times the rule matched in it), and
// Scanned is how many rows of the column were scanned (a NULL is not).
//
// For a JSON column, a finding is per path: Path is where in the document the
// rule matched ("$.profile.email", "$.list[*]"), and Rows counts the rows that
// matched there. It is empty for any other column. It is overPath when the (column,
// rule) matched at more than maxPaths distinct paths, and then Rows counts the
// rows the rule matched at a path of the document (a value that is not JSON has
// its own finding, with no path).
type Finding struct {
	DB      string `json:"database"`
	Table   string `json:"table"`
	Column  string `json:"column"`
	Path    string `json:"path"`
	Rule    string `json:"rule"`
	Rows    int64  `json:"rows"`
	Scanned int64  `json:"scanned"`
	// SamplePercent is the share of the rows that were read (B-182), 1 to 100. It
	// is 0, and not in the JSON, for a scan of every row.
	SamplePercent int `json:"sample_percent,omitempty"`
	// Masked is set by Mark: the rules of a dump would mask the finding (B-179).
	// It is not part of the output unless the writers for it are used.
	Masked bool `json:"-"`
}

// Reader is what Run reads from: a *source.Snapshot behind Open, or a fake in
// tests.
type Reader interface {
	// Use selects the database whose tables are read next.
	Use(ctx context.Context, db string) error
	// Tables returns the base tables of the selected database.
	Tables(ctx context.Context) ([]source.TableInfo, error)
	// EachCells reads the named columns of the rows of a table, unsorted and
	// without scratch files. The cells are valid until fn returns. A sample limits
	// the rows to a share chosen by the values of its columns.
	EachCells(ctx context.Context, table string, columns []string, sample source.Sample, fn func(cells []sql.RawBytes) error) error
}

// A denylist on purpose (B-177, review ledger R-239): a type that is not listed is
// scanned, so an unknown text type is never skipped without a word.
//
// notText are the TypeNames (database/sql's DatabaseTypeName) of the columns that
// are not scanned: the bytes of a binary string, a bit string, a spatial value and
// a vector are not text that a rule written for text can read.
var notText = map[string]bool{
	"BINARY": true, "VARBINARY": true,
	"TINYBLOB": true, "BLOB": true, "MEDIUMBLOB": true, "LONGBLOB": true,
	"BIT":      true,
	"GEOMETRY": true, "POINT": true, "LINESTRING": true, "POLYGON": true,
	"MULTIPOINT": true, "MULTILINESTRING": true, "MULTIPOLYGON": true, "GEOMETRYCOLLECTION": true,
	"VECTOR": true,
}

// Scannable reports whether a column of the type is scanned.
func Scannable(typeName string) bool { return !notText[strings.ToUpper(typeName)] }

// Run scans every table of dbs, in one pass over each, and returns the findings
// ordered by database, table, column, path and rule (bytewise), so the same data gives
// the same report. Only a (column, rule) that matched at least one row is listed.
// A failure names the table and never carries a value. Run logs nothing: Execute
// is the one that warns about a (column, rule) with too many JSON paths.
func Run(ctx context.Context, r Reader, cfg *scan.Config, dbs []string) ([]Finding, error) {
	return run(ctx, r, cfg, dbs, 0, slog.New(slog.DiscardHandler))
}

// run is Run with a share of the rows to read (0 or 100: every row) and a logger
// for the warnings.
func run(ctx context.Context, r Reader, cfg *scan.Config, dbs []string, percent int, log *slog.Logger) ([]Finding, error) {
	cfg = cfg.WithLogger(log)
	var out []Finding
	for _, db := range dbs {
		if err := r.Use(ctx, db); err != nil {
			return nil, fmt.Errorf("database %q: %w", db, err)
		}
		tables, err := r.Tables(ctx)
		if err != nil {
			return nil, fmt.Errorf("database %q: %w", db, err)
		}
		for _, t := range tables {
			found, err := scanTable(ctx, r, cfg, db, t, percent, log)
			if err != nil {
				return nil, fmt.Errorf("table %s.%s: %w", db, t.Name, err)
			}
			out = append(out, found...)
		}
	}
	sortFindings(out)
	return out, nil
}

// sortFindings orders findings by database, table, column, path and rule (bytewise).
func sortFindings(fs []Finding) {
	slices.SortFunc(fs, func(a, b Finding) int {
		return strings.Compare(a.DB+"\x00"+a.Table+"\x00"+a.Column+"\x00"+a.Path+"\x00"+a.Rule,
			b.DB+"\x00"+b.Table+"\x00"+b.Column+"\x00"+b.Path+"\x00"+b.Rule)
	})
}

// ruleState is what one (column, rule) has found so far.
type ruleState struct {
	rows int64 // rows the rule matched in, however many paths
	// paths counts, per path, the rows that matched there. It is nil for a column
	// that is not JSON, and nil again once the rule has more than maxPaths
	// distinct paths (over): it never holds more than maxPaths entries.
	paths map[string]int64
	over  bool
	// whole counts the rows of a JSON column that held a value that is not JSON
	// and matched the rule: they have no path and take no place among maxPaths.
	whole int64
}

// colScan scans the cells of one column and keeps what its rules found.
type colScan struct {
	cfg               *scan.Config
	log               *slog.Logger
	db, table, column string
	path              string // DB.TABLE.COLUMN, what the rules see
	json              bool
	scanned           int64
	rules             map[string]*ruleState
	seenRule          map[string]bool    // the rules that matched in the current cell
	seenPath          map[[2]string]bool // the (rule, path) pairs that matched in it
}

func newColScan(cfg *scan.Config, log *slog.Logger, db, table string, c sqlvalue.Column) *colScan {
	return &colScan{
		cfg: cfg, log: log, db: db, table: table, column: c.Name,
		path:     db + "." + table + "." + c.Name,
		json:     strings.EqualFold(c.TypeName, "JSON"),
		rules:    map[string]*ruleState{},
		seenRule: map[string]bool{}, seenPath: map[[2]string]bool{},
	}
}

// cell scans the value of one row; a nil cell is NULL and is not scanned.
func (c *colScan) cell(cell sql.RawBytes) {
	if cell == nil {
		return
	}
	c.scanned++
	clear(c.seenRule)
	clear(c.seenPath)
	var doc any
	if !c.json || json.Unmarshal(cell, &doc) != nil {
		// Not a JSON column, or not JSON after all: scan it whole rather than skip it.
		for _, m := range c.cfg.Scan(c.path, string(cell)) {
			c.hit("", m.RuleID)
		}
		return
	}
	// A rule that has only a path flags the column, not a place in the document:
	// it is asked once, for the whole text, and reported with no path.
	for _, m := range c.cfg.ScanColumn(c.path, string(cell)) {
		c.hit("", m.RuleID)
	}
	walkLeaves(doc, "$", func(path, s string) {
		for _, m := range c.cfg.ScanValue(c.path, s) {
			c.hit(path, m.RuleID)
		}
	})
}

func (c *colScan) hit(path, ruleID string) {
	st := c.rules[ruleID]
	if st == nil {
		st = &ruleState{}
		if c.json {
			st.paths = map[string]int64{}
		}
		c.rules[ruleID] = st
	}
	if !c.seenRule[ruleID] {
		c.seenRule[ruleID] = true
		st.rows++
	}
	key := [2]string{ruleID, path}
	if st.paths == nil && !st.over || c.seenPath[key] {
		return
	}
	c.seenPath[key] = true
	if path == "" {
		// A value of a JSON column that is not JSON: no path, and no place in the limit.
		st.whole++
		return
	}
	if st.over {
		return
	}
	st.paths[path]++
	if len(st.paths) > maxPaths {
		st.over, st.paths = true, nil
		c.log.Warn("too many distinct JSON paths matched a rule; they are reported as one path \"*\"",
			"database", c.db, "table", c.table, "column", c.column, "rule", ruleID, "limit", maxPaths)
	}
}

// findings lists what the column found, unsorted.
func (c *colScan) findings() []Finding {
	var out []Finding
	for rule, st := range c.rules {
		f := Finding{DB: c.db, Table: c.table, Column: c.column, Rule: rule, Scanned: c.scanned}
		if st.whole > 0 {
			f.Rows = st.whole
			out = append(out, f)
		}
		switch {
		case st.over:
			f.Path, f.Rows = overPath, st.rows-st.whole
			out = append(out, f)
		case st.paths != nil:
			for p, n := range st.paths {
				f.Path, f.Rows = p, n
				out = append(out, f)
			}
		default:
			f.Rows = st.rows
			out = append(out, f)
		}
	}
	return out
}

// sampleOf returns the sample of a table: the rows are chosen by the key when the
// table has one, else by every column that is read. A column that is not scanned
// (a BLOB, say) makes the key unusable; the columns read decide then.
func sampleOf(t source.TableInfo, names []string, percent int) source.Sample {
	if percent <= 0 || percent >= 100 {
		return source.Sample{}
	}
	types := make(map[string]string, len(t.Columns))
	for _, c := range t.Columns {
		types[c.Name] = c.TypeName
	}
	// A key with a column that is not scanned is not used as a whole: a part of a
	// composite key would keep or drop together every row that shares that part.
	by := append([]string(nil), t.OrderBy...)
	for _, k := range by {
		if typ, ok := types[k]; !ok || !Scannable(typ) {
			by = nil
			break
		}
	}
	if len(by) == 0 {
		by = names
	}
	return source.Sample{Percent: percent, By: by}
}

// scanTable reads the scannable columns of one table.
func scanTable(ctx context.Context, r Reader, cfg *scan.Config, db string, t source.TableInfo, percent int, log *slog.Logger) ([]Finding, error) {
	var names []string
	var cols []*colScan
	for _, c := range t.Columns {
		if Scannable(c.TypeName) {
			names = append(names, c.Name)
			cols = append(cols, newColScan(cfg, log, db, t.Name, c))
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	err := r.EachCells(ctx, t.Name, names, sampleOf(t, names, percent), func(cells []sql.RawBytes) error {
		for i, cell := range cells {
			cols[i].cell(cell)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, c := range cols {
		out = append(out, c.findings()...)
	}
	if percent > 0 && percent < 100 {
		for i := range out {
			out[i].SamplePercent = percent
		}
	}
	return out, nil
}

// walkLeaves calls fn with the path and the (decoded) value of every string in
// doc. Numbers, booleans, nulls and the names of keys are not visited. The
// elements of an array share one path, "[*]".
func walkLeaves(doc any, path string, fn func(path, s string)) {
	switch v := doc.(type) {
	case string:
		fn(path, v)
	case map[string]any:
		for k, e := range v {
			walkLeaves(e, mask.JSONPathKey(path, k), fn)
		}
	case []any:
		p := mask.JSONPathWildcard(path)
		for _, e := range v {
			walkLeaves(e, p, fn)
		}
	}
}

// Options is what Execute needs.
type Options struct {
	Source        source.Config
	DBs           []string
	ExcludeTables []string
	// Config holds the rules.
	Config *scan.Config
	// Rules, when set, are the masking rules (B-179): they are checked against the
	// catalog before any row is read, and every finding is marked Masked or not.
	Rules *mask.Rules
	// SuggestPath, when set, is a new file that Execute writes a draft of masking
	// rules to (B-183, see Suggest). An existing file is an error.
	SuggestPath string
	// DumpDir, when set, is a directory of the files of a mysqldance dump (B-193):
	// they are read instead of a database, and Source, ExcludeTables and
	// SamplePercent are not used. DBs may then be empty, for every database of the
	// directory.
	DumpDir string
	// SamplePercent, when 1 to 100, reads only that share of the rows of each table
	// (B-182); 0 reads every row.
	SamplePercent int
	Log           *slog.Logger
}

// SuggestWriteError is the error of Execute when only the draft of --suggest could
// not be written. The findings returned with it are complete.
type SuggestWriteError struct{ Err error }

func (e *SuggestWriteError) Error() string { return "--suggest: " + e.Err.Error() }
func (e *SuggestWriteError) Unwrap() error { return e.Err }

// Execute scans the databases in one snapshot, as of the same point in time as a
// dump of the same databases would show.
func Execute(ctx context.Context, opt Options) (findings []Finding, err error) {
	if opt.Config == nil {
		return nil, errors.New("no rules")
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	var rd Reader
	var catalog func(dbs []string) (mask.Catalog, error)
	dbs := opt.DBs
	if opt.DumpDir != "" {
		// The files of a dump (B-193): the databases are those of the directory
		// unless some are named.
		dr, err := dumpread.Open(opt.DumpDir, opt.Log)
		if err != nil {
			return nil, err
		}
		if len(dbs) == 0 {
			dbs = dr.Databases()
		}
		rd, catalog = dr, dr.Catalog
	} else {
		cfg := opt.Source
		cfg.Log = opt.Log
		cfg.ExcludeTables = opt.ExcludeTables
		snap, err := source.Open(ctx, cfg, dbs...)
		if err != nil {
			return nil, err
		}
		defer func() { err = errors.Join(err, snap.Close()) }()
		rd = snapshotReader{snap: snap, log: opt.Log}
		catalog = func(dbs []string) (mask.Catalog, error) { return snap.MaskCatalog(ctx, dbs) }
	}
	var cov *mask.Coverage
	var cat mask.Catalog
	if opt.Rules != nil || opt.SuggestPath != "" {
		if cat, err = catalog(dbs); err != nil {
			return nil, err
		}
	}
	if opt.Rules != nil {
		// A rule for a database that is not scanned is an error, as in scan-k and a
		// dump, never ignored (B-179, review ledger R-252).
		if cov, err = opt.Rules.Coverage(cat, mask.DefaultRegistry()); err != nil {
			return nil, fmt.Errorf("mask rules: %w", err)
		}
	}
	findings, err = run(ctx, rd, opt.Config, dbs, opt.SamplePercent, opt.Log)
	if err != nil {
		return nil, err
	}
	// With the files of a dump, a value found is a value left, whatever the rules
	// cover: the files may come from other rules or a transform that did not
	// work, so no finding is marked Masked (B-193).
	if cov != nil && opt.DumpDir == "" {
		Mark(findings, cov)
	}
	if opt.SuggestPath != "" {
		draft, err := Suggest(findings, cat, opt.Rules)
		if err != nil {
			return nil, err
		}
		if err := WriteSuggestFile(opt.SuggestPath, draft); err != nil {
			// The scan itself succeeded: the findings are returned with the error, so
			// that the caller can still print the report.
			return findings, &SuggestWriteError{Err: err}
		}
	}
	return findings, nil
}

// Coverer tells whether a dump would mask a finding: *mask.Coverage.
type Coverer interface {
	Masked(db, table, column, path string) bool
}

// Mark sets Masked of every finding.
func Mark(findings []Finding, c Coverer) {
	for i := range findings {
		f := &findings[i]
		f.Masked = c.Masked(f.DB, f.Table, f.Column, f.Path)
	}
}

// Unmasked counts the findings that Mark found not covered.
func Unmasked(findings []Finding) int {
	n := 0
	for _, f := range findings {
		if !f.Masked {
			n++
		}
	}
	return n
}

// snapshotReader adapts a Snapshot to Reader: it logs what Tables warns about.
type snapshotReader struct {
	snap *source.Snapshot
	log  *slog.Logger
}

func (r snapshotReader) Use(ctx context.Context, db string) error { return r.snap.Use(ctx, db) }

func (r snapshotReader) Tables(ctx context.Context) ([]source.TableInfo, error) {
	tables, warnings, err := r.snap.Tables(ctx)
	for _, w := range warnings {
		if w.Kind != source.WarnSort { // a scan does not sort, so a warning about the sort does not apply
			r.log.Warn(w.Message, "table", w.Table)
		}
	}
	return tables, err
}

func (r snapshotReader) EachCells(ctx context.Context, table string, columns []string, sample source.Sample, fn func([]sql.RawBytes) error) error {
	return r.snap.EachCells(ctx, table, columns, sample, fn)
}

// WriteTable writes the findings as a table of text.
func WriteTable(w io.Writer, findings []Finding) error { return writeTable(w, findings, false) }

// WriteTableMasked is WriteTable with the column MASKED (yes or no), for a scan
// that was given masking rules.
func WriteTableMasked(w io.Writer, findings []Finding) error { return writeTable(w, findings, true) }

func writeTable(w io.Writer, findings []Finding, masked bool) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	head := "DATABASE\tTABLE\tCOLUMN\tPATH\tRULE\tROWS\tSCANNED"
	if masked {
		head += "\tMASKED"
	}
	if _, err := fmt.Fprintln(tw, head); err != nil {
		return err
	}
	for _, f := range findings {
		cols := []string{f.DB, f.Table, f.Column, f.Path, f.Rule,
			strconv.FormatInt(f.Rows, 10), strconv.FormatInt(f.Scanned, 10)}
		if masked {
			cols = append(cols, yesNo(f.Masked))
		}
		if _, err := fmt.Fprintln(tw, strings.Join(cols, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// WriteJSON writes one JSON object per finding, one per line.
func WriteJSON(w io.Writer, findings []Finding) error {
	return writeJSON(w, findings, func(f Finding) any { return f })
}

// maskedFinding is a finding with the key "masked" after the others.
type maskedFinding struct {
	Finding
	Masked bool `json:"masked"`
}

// WriteJSONMasked is WriteJSON with the key "masked", for a scan that was given
// masking rules.
func WriteJSONMasked(w io.Writer, findings []Finding) error {
	return writeJSON(w, findings, func(f Finding) any { return maskedFinding{Finding: f, Masked: f.Masked} })
}

func writeJSON(w io.Writer, findings []Finding, wrap func(Finding) any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, f := range findings {
		if err := enc.Encode(wrap(f)); err != nil {
			return err
		}
	}
	return nil
}
