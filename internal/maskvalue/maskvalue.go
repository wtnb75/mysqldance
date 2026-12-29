// Package maskvalue masks values that are given on their own (B-200): it reads one
// value per line, makes the value the dump's rule of one column makes of it, and
// writes one line per value. It reads no row of any table: the server is asked for
// the catalog only (the type and the character set of the columns), and the
// transform is the one of the dump (mask.Plan.Column).
//
// The values it reads and writes are the ones the rules hide, so the caller must
// make sure that whoever sees the output may see them. An error never holds a
// value: it names the line number only.
package maskvalue

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"mysqldance/internal/mask"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// Options is what Execute needs.
type Options struct {
	Source source.Config
	// Column is the column whose rule is applied, as DB.TABLE.COLUMN.
	Column string
	Rules  *mask.Rules
	// Salt is the salt of the transforms that need one, or nil.
	Salt *mask.Salt
	// In holds the values, one per line; Out receives the masked ones.
	In  io.Reader
	Out io.Writer
	Log *slog.Logger
}

// snapshot is what Execute reads from a server; *source.Snapshot implements it.
type snapshot interface {
	MaskCatalog(ctx context.Context, dbs []string) (mask.Catalog, error)
	Close() error
}

// openSnapshot opens the snapshot of Execute; a test replaces it.
var openSnapshot = func(ctx context.Context, cfg source.Config, dbs ...string) (snapshot, error) {
	return source.Open(ctx, cfg, dbs...)
}

// Execute reads the catalog of the databases of the column and of the rules, as a
// dump checks the rules, and then masks the values of In. It reads no row. The
// connection takes no lock (no data is read, so there is nothing to keep
// consistent).
func Execute(ctx context.Context, opt Options) (err error) {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	key, err := mask.SplitKey(opt.Column)
	if err != nil {
		return fmt.Errorf("--column: %w", err)
	}
	dbs := []string{key.DB}
	var more []string
	for _, e := range opt.Rules.Entries {
		if e.Key.DB != key.DB && !slices.Contains(more, e.Key.DB) {
			more = append(more, e.Key.DB)
		}
	}
	slices.Sort(more)
	dbs = append(dbs, more...)
	cfg := opt.Source
	cfg.Log = opt.Log
	cfg.NoLock = true
	snap, err := openSnapshot(ctx, cfg, dbs...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, snap.Close()) }()
	cat, err := snap.MaskCatalog(ctx, dbs)
	if err != nil {
		return err
	}
	plan, err := opt.Rules.Resolve(cat, mask.DefaultRegistry(), opt.Salt, opt.Log)
	if err != nil {
		return fmt.Errorf("mask rules: %w", err)
	}
	return Mask(opt.In, opt.Out, plan, cat, key)
}

// Mask is Execute after the catalog is read: it finds the column of key in cat,
// takes its transform from plan, and writes the masked value of each line of in.
// The column must exist and have a rule that changes values, or it is an error
// before the first line is read.
func Mask(in io.Reader, out io.Writer, plan *mask.Plan, cat mask.Catalog, key mask.Key) error {
	db, tbl, col, err := findColumn(cat, key)
	if err != nil {
		return err
	}
	cols := make([]sqlvalue.Column, len(tbl.Columns))
	for i, c := range tbl.Columns {
		cols[i] = sqlvalue.Column{Name: c.Name, TypeName: c.TypeName, CharacterSet: c.CharacterSet}
	}
	fn, err := plan.Column(db, tbl.Name, cols, col.Name)
	if err != nil {
		return err
	}
	typeName := col.TypeName
	br := bufio.NewReader(in)
	w := bufio.NewWriter(out)
	for line := 1; ; line++ {
		text, rerr := br.ReadBytes('\n')
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return fmt.Errorf("reading the values: %w", rerr)
		}
		if len(text) == 0 {
			break
		}
		text = trimEOL(text)
		raw, err := parseValue(*col, text)
		if err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		res, err := fn(sqlvalue.NewValue(typeName, raw, false))
		if err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		if _, err := w.WriteString(render(res)); err != nil {
			return err
		}
		if err := w.WriteByte('\n'); err != nil {
			return err
		}
		// Each answer is flushed, so that a pipe that feeds the values one by one
		// gets them back one by one.
		if err := w.Flush(); err != nil {
			return err
		}
		if rerr != nil {
			break
		}
	}
	return w.Flush()
}

// findColumn finds the table and the column of key in cat in the catalog's own
// spelling (names of tables as the server compares them, columns without regard
// to case). A view, a table left out and a column that is not output are errors,
// as for a rule.
func findColumn(cat mask.Catalog, key mask.Key) (string, *mask.CatalogTable, *mask.CatalogColumn, error) {
	spec := key.DB + "." + key.Table + "." + key.Column
	tables, ok := cat.Databases[key.DB]
	if !ok {
		return "", nil, nil, fmt.Errorf("column %s: database %q does not exist", spec, key.DB)
	}
	var tbl *mask.CatalogTable
	for i := range tables {
		if tables[i].Name == key.Table {
			tbl = &tables[i]
			break
		}
		if tbl == nil && cat.FoldTableCase && strings.EqualFold(tables[i].Name, key.Table) {
			tbl = &tables[i]
		}
	}
	if tbl == nil {
		return "", nil, nil, fmt.Errorf("column %s: table %q does not exist", spec, key.Table)
	}
	if tbl.View {
		return "", nil, nil, fmt.Errorf("column %s: %q is a view", spec, tbl.Name)
	}
	for i := range tbl.Columns {
		if strings.EqualFold(tbl.Columns[i].Name, key.Column) {
			if tbl.Columns[i].Generated {
				return "", nil, nil, fmt.Errorf("column %s is generated, so it is not output", spec)
			}
			return key.DB, tbl, &tbl.Columns[i], nil
		}
	}
	return "", nil, nil, fmt.Errorf("column %s: no such column %q in table %q", spec, key.Column, tbl.Name)
}

// trimEOL removes the line end: a newline, and the carriage return before it.
// A carriage return with no newline after it is part of the value.
func trimEOL(b []byte) []byte {
	if !bytes.HasSuffix(b, []byte("\n")) {
		return b
	}
	b = bytes.TrimSuffix(b, []byte("\n"))
	return bytes.TrimSuffix(b, []byte("\r"))
}

var decimalText = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// intBits is the width of each integer type of the server.
var intBits = map[string]int{"TINYINT": 8, "SMALLINT": 16, "MEDIUMINT": 24, "INT": 32, "INTEGER": 32, "BIGINT": 64}

// parseValue checks that text can be a value of the column and returns the bytes
// the text protocol would deliver for it. It checks the form (a number is a
// number in the range of its type, text is valid in the character set of the
// column, JSON is JSON); whether the transform takes the value is for the
// transform. The error never holds the value.
func parseValue(col mask.CatalogColumn, text []byte) ([]byte, error) {
	typeName := strings.ToUpper(strings.TrimSpace(col.TypeName))
	unsigned := strings.HasPrefix(typeName, "UNSIGNED ")
	typeName = strings.TrimPrefix(typeName, "UNSIGNED ")
	bad := func(what string) error { return fmt.Errorf("the value is not %s", what) }
	switch typeName {
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "INTEGER", "BIGINT":
		// The server delivers an integer in its canonical form ("+5" and "007"
		// are 5 and 7), so the text is written back that way.
		bits := intBits[typeName]
		if unsigned {
			n, err := strconv.ParseUint(strings.TrimPrefix(string(text), "+"), 10, bits)
			if err != nil {
				return nil, bad("an unsigned integer that fits the column type")
			}
			text = []byte(strconv.FormatUint(n, 10))
		} else {
			n, err := strconv.ParseInt(string(text), 10, bits)
			if err != nil {
				return nil, bad("an integer that fits the column type")
			}
			text = []byte(strconv.FormatInt(n, 10))
		}
	case "YEAR":
		n, err := strconv.ParseUint(string(text), 10, 16)
		if err != nil {
			return nil, bad("a year")
		}
		text = []byte(strconv.FormatUint(n, 10))
	case "DECIMAL", "NUMERIC":
		if !decimalText.Match(text) {
			return nil, bad("a decimal number")
		}
		canon, ok := canonicalDecimal(string(text), col.ColumnType)
		if !ok {
			return nil, bad("a decimal number that fits the precision and scale of the column")
		}
		text = []byte(canon)
	case "DOUBLE":
		if d, err := strconv.ParseFloat(string(text), 64); err != nil || math.IsNaN(d) || math.IsInf(d, 0) {
			return nil, bad("a finite number")
		}
	case "FLOAT":
		d, err := strconv.ParseFloat(string(text), 32)
		if err != nil || math.IsNaN(d) || math.IsInf(d, 0) {
			return nil, bad("a finite single-precision number")
		}
		// As the dump reads it: the exact value of the float32, in its shortest form.
		exact, err := sqlvalue.ExactFloat([]byte(strconv.FormatFloat(d, 'g', -1, 64)))
		if err != nil {
			return nil, bad("a finite single-precision number")
		}
		return exact, nil
	case "JSON":
		if !json.Valid(text) {
			return nil, bad("valid JSON")
		}
	}
	if col.CharacterSet != "" {
		if !utf8.Valid(text) {
			return nil, bad("valid UTF-8")
		}
		switch strings.ToLower(col.CharacterSet) {
		case "ascii":
			for _, b := range text {
				if b >= 0x80 {
					return nil, bad("in the character set of the column (ascii)")
				}
			}
		case "utf8", "utf8mb3":
			for _, r := range string(text) {
				if r > 0xFFFF {
					return nil, bad("in the character set of the column (utf8mb3)")
				}
			}
		}
	}
	return text, nil
}

// canonicalDecimal writes a decimal as the server delivers it for a column of
// the type columnType ("decimal(10,2)"): no leading zeros, no sign on a zero,
// and exactly as many fraction digits as the scale. A value with more fraction
// digits than the scale, or more digits than the precision, does not fit. A
// columnType without precision and scale is the default decimal(10,0).
func canonicalDecimal(text, columnType string) (string, bool) {
	precision, scale := 10, 0
	lower := strings.ToLower(columnType)
	if i := strings.Index(lower, "("); i >= 0 {
		if j := strings.Index(lower[i:], ")"); j > 0 {
			parts := strings.Split(lower[i+1:i+j], ",")
			if p, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil {
				precision = p
				scale = 0
				if len(parts) == 2 {
					sc, err := strconv.Atoi(strings.TrimSpace(parts[1]))
					if err != nil {
						return "", false
					}
					scale = sc
				}
			}
		}
	}
	neg := strings.HasPrefix(text, "-")
	text = strings.TrimPrefix(text, "-")
	intPart, frac, _ := strings.Cut(text, ".")
	if len(frac) > scale {
		return "", false
	}
	frac += strings.Repeat("0", scale-len(frac))
	intPart = strings.TrimLeft(intPart, "0")
	if len(intPart) > precision-scale {
		return "", false
	}
	if intPart == "" {
		intPart = "0"
	}
	out := intPart
	if scale > 0 {
		out += "." + frac
	}
	if neg && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out, true
}

// render writes a value on one line: a NULL as NULL, and a newline, a carriage
// return and a backslash of a text as \n, \r and \\, so that one value is
// always one line.
func render(v sqlvalue.Value) string {
	if v.IsNull() {
		return "NULL"
	}
	s := string(v.Bytes())
	if !strings.ContainsAny(s, "\n\r\\") {
		return s
	}
	return strings.NewReplacer("\\", `\\`, "\n", `\n`, "\r", `\r`).Replace(s)
}
