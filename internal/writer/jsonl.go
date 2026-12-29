package writer

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"unicode/utf8"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// jsonlFormatVersion identifies the layout of <db>.00-schema.json. It changes
// when the shape or the meaning of a field that is always written changes. A
// field that is written only in some runs does not change it: "masked" is left
// out of an unmasked schema, so unmasked output keeps the same bytes and the
// same version (B-299).
const jsonlFormatVersion = "mysqldance-jsonl-1"

// jsonlFormatsDoc describes every value format a column of schema.json can
// name. The text is part of the output and changes only with the format.
var jsonlFormatsDoc = jsonlFormats{
	Number:        "JSON number (TINYINT, SMALLINT, MEDIUMINT, INT and their UNSIGNED forms, YEAR, FLOAT, DOUBLE, REAL); negative zero is written -0.0",
	DecimalString: "JSON string of decimal digits (BIGINT, DECIMAL, NUMERIC, BIT); BIGINT and DECIMAL keep every digit, and the width of a BIT column is in its type",
	HexString:     "JSON string of uppercase hex digits without a prefix (BINARY, VARBINARY, BLOB, GEOMETRY, VECTOR)",
	String:        "JSON string of UTF-8 text (CHAR, VARCHAR, TEXT, ENUM, SET, JSON)",
	DateTime:      "JSON string in MySQL's text format, such as 2024-01-02 03:04:05.000000 (DATE, DATETIME, TIMESTAMP, TIME)",
}

const (
	jsonlNullNote = `JSON null; an empty string is ""`
	jsonlTextNote = `text is UTF-8 as it is (non-ASCII is not \uXXXX-escaped); quotes, backslashes and control characters use JSON escapes`
)

// jsonlFormats is the "formats" object of schema.json: what each column
// "format" means.
type jsonlFormats struct {
	Number        string `json:"number"`
	DecimalString string `json:"decimal-string"`
	HexString     string `json:"hex-string"`
	String        string `json:"string"`
	DateTime      string `json:"date-time"`
}

// jsonlSchemaDoc is the JSON document of <db>.00-schema.json.
type jsonlSchemaDoc struct {
	Database string             `json:"database"`
	Format   string             `json:"format"`
	Masked   *jsonlMasked       `json:"masked,omitempty"`
	Formats  jsonlFormats       `json:"formats"`
	Null     string             `json:"null"`
	Text     string             `json:"text"`
	Tables   []jsonlSchemaTable `json:"tables"`
}

// jsonlMasked is the "masked" key of schema.json, written only when the run
// masked (B-299): the rules hash and the salt fingerprint of the masked-output
// marker, the same values as rules= and salt= of the SQL marker line.
type jsonlMasked struct {
	Rules string `json:"rules"`
	Salt  string `json:"salt"`
}

type jsonlSchemaTable struct {
	Name    string              `json:"name"`
	Columns []jsonlSchemaColumn `json:"columns"`
}

type jsonlSchemaColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Charset  string `json:"charset"`
	Format   string `json:"format"`
}

// JSONL writes the JSON Lines output of --format jsonl (B-256): one
// <db>.00-schema.json per database, and <db>.10-data.<table>.jsonl data files
// with one row per line. A row is a JSON object whose keys are the columns in
// column order and whose values follow the column's format in schema.json.
//
// Values are written as they are read, in the order the rows arrive. NULL vs
// "" is null vs "", binary columns are uppercase hex strings, BIGINT and DECIMAL
// are strings (so no reader loses digits), and a value that is not valid UTF-8
// or kept bytes its character set has no character for stops the run instead
// of being written lossy.
//
// The view and the other objects besides tables are not output: the triggers,
// routines and events are reported by DropUnsupported, and WriteSchema warns
// for each view. Indexes, foreign keys and CHECK constraints are not in
// schema.json either (see the README).
//
// With a mark (Marked, B-299), schema.json carries a "masked" object with the
// rules hash and salt fingerprint of the marker; data files carry no marker.
type JSONL struct {
	data datafile.Options
	mark string
}

// NewJSONL returns a JSON Lines writer. opt.RowsPerFile splits a table into
// files by the same rule as the SQL writers; the other options are unused.
func NewJSONL(opt datafile.Options) *JSONL { return &JSONL{data: opt} }

// JSONL implements JSONLWriter.
func (j *JSONL) JSONL() {}

// SetMarker implements Marked. The rule hash and salt fingerprint of mark go
// into schema.json's "masked" key; "" leaves it out.
func (j *JSONL) SetMarker(mark string) { j.mark = mark }

// NeedsDefs implements Writer: schema.json is built from the table definitions.
func (j *JSONL) NeedsDefs() bool { return true }

// jsonKind is how a column's values are written in JSON.
type jsonKind int

const (
	jsonKindString jsonKind = iota
	jsonKindNumber
	jsonKindDecimalString
	jsonKindBit
	jsonKindHex
	jsonKindDateTime
)

// format returns the column "format" of schema.json and the key in its
// "formats" object.
func (k jsonKind) format() string {
	switch k {
	case jsonKindNumber:
		return "number"
	case jsonKindDecimalString, jsonKindBit:
		return "decimal-string"
	case jsonKindHex:
		return "hex-string"
	case jsonKindDateTime:
		return "date-time"
	}
	return "string"
}

// jsonlKindOf classifies a column from database/sql's DatabaseTypeName, like
// sqlvalue.Literal does. A type it does not name is text.
func jsonlKindOf(typeName string) jsonKind {
	t := strings.ToUpper(strings.TrimSpace(typeName))
	t = strings.TrimPrefix(t, "UNSIGNED ")
	switch t {
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "INTEGER", "YEAR", "FLOAT", "DOUBLE", "REAL":
		return jsonKindNumber
	case "BIGINT", "DECIMAL", "NUMERIC":
		return jsonKindDecimalString
	case "BIT":
		return jsonKindBit
	case "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY", "GEOMETRY", "VECTOR":
		return jsonKindHex
	case "DATE", "DATETIME", "TIMESTAMP", "TIME":
		return jsonKindDateTime
	}
	return jsonKindString
}

// jsonlCol is one output column of a table, prepared for the row writer.
type jsonlCol struct {
	name string
	kind jsonKind
	key  []byte // "name", JSON-escaped, with the colon
}

// WriteSchema implements Writer. Generated columns are left out with a
// warning, and each view is not output with a warning. With a marker set, the
// document has the "masked" key (B-299).
func (j *JSONL) WriteSchema(w io.Writer, s Schema) error {
	var masked *jsonlMasked
	if j.mark != "" {
		rules, salt, ok := mask.MarkerParts(j.mark)
		if !ok {
			return fmt.Errorf("the masked-output marker is malformed")
		}
		masked = &jsonlMasked{Rules: rules, Salt: salt}
	}
	doc := jsonlSchemaDoc{
		Database: s.DB,
		Format:   jsonlFormatVersion,
		Masked:   masked,
		Formats:  jsonlFormatsDoc,
		Null:     jsonlNullNote,
		Text:     jsonlTextNote,
		Tables:   make([]jsonlSchemaTable, 0, len(s.Tables)),
	}
	var warnings warnList
	for _, t := range s.Tables {
		if !utf8.ValidString(t.Name) {
			return fmt.Errorf("a table name is not valid UTF-8")
		}
		def, ok := s.Defs[t.Name]
		if !ok {
			return fmt.Errorf("table %s: no table definition was read", sqlvalue.QuoteIdent(t.Name))
		}
		cols, err := outputColumns(t, def, func(format string, a ...any) {
			warnings.add(t.Name, "table %s: "+format, append([]any{sqlvalue.QuoteIdent(t.Name)}, a...)...)
		})
		if err != nil {
			return fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
		}
		tab := jsonlSchemaTable{Name: t.Name, Columns: make([]jsonlSchemaColumn, len(cols))}
		for i, c := range cols {
			if !utf8.ValidString(c.Name) {
				return fmt.Errorf("table %s: a column name is not valid UTF-8", sqlvalue.QuoteIdent(t.Name))
			}
			tab.Columns[i] = jsonlSchemaColumn{
				Name:     c.Name,
				Type:     c.Type,
				Nullable: c.Nullable,
				Charset:  c.CharacterSet,
				Format:   jsonlKindOf(t.Columns[i].TypeName).format(),
			}
		}
		doc.Tables = append(doc.Tables, tab)
	}
	for _, v := range s.Views {
		warnings.noTable("view %s is not output with --format jsonl", sqlvalue.QuoteIdent(v.Name))
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := w.Write(b); err != nil {
		return err
	}
	emit(s.Warn, warnings)
	return nil
}

// NewRowWriter implements Writer. Each row is written as one JSON object line
// when it arrives; the file is cut after a row whose key hash modulo
// RowsPerFile is zero, exactly where the SQL writers cut their files.
func (j *JSONL) NewRowWriter(db string, t source.TableInfo, open OpenFile) (RowWriter, error) {
	if t.Def == nil {
		return nil, fmt.Errorf("table %s: no table definition was read", sqlvalue.QuoteIdent(t.Name))
	}
	defCols, err := outputColumns(t, *t.Def, nil)
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
	}
	cols := make([]jsonlCol, len(defCols))
	for i, c := range defCols {
		if !utf8.ValidString(c.Name) {
			return nil, fmt.Errorf("table %s: a column name is not valid UTF-8", sqlvalue.QuoteIdent(t.Name))
		}
		key := make([]byte, 0, len(c.Name)+3)
		key = appendJSONString(key, []byte(c.Name))
		key = append(key, ':')
		cols[i] = jsonlCol{name: c.Name, kind: jsonlKindOf(t.Columns[i].TypeName), key: key}
	}
	return &jsonlRowWriter{
		db: db, table: t.Name, cols: cols, keyCols: keyColumns(t), opt: j.data, open: open,
	}, nil
}

// jsonlFile is one open data file with its write buffer.
type jsonlFile struct {
	wc io.WriteCloser
	bw *bufio.Writer
}

// jsonlRowWriter is the RowWriter of JSONL.
type jsonlRowWriter struct {
	db, table string
	cols      []jsonlCol
	keyCols   []int
	opt       datafile.Options
	open      OpenFile
	file      *jsonlFile
	buf       []byte
	nextNew   bool
	err       error
}

func (w *jsonlRowWriter) openFile() error {
	wc, err := w.open()
	if err != nil {
		return err
	}
	w.file = &jsonlFile{wc: wc, bw: bufio.NewWriter(wc)}
	return nil
}

func (w *jsonlRowWriter) closeFile() error {
	f := w.file
	w.file = nil
	if f == nil {
		return nil
	}
	return errors.Join(f.bw.Flush(), f.wc.Close())
}

// line renders one row as a JSON object line. On error the message names the
// table and the column and never shows a value.
func (w *jsonlRowWriter) line(row []sqlvalue.Value) ([]byte, error) {
	if len(row) != len(w.cols) {
		return nil, fmt.Errorf("table %q: a row has %d values, the table has %d columns", w.db+"."+w.table, len(row), len(w.cols))
	}
	line := append(w.buf[:0], '{')
	for i, v := range row {
		if i > 0 {
			line = append(line, ',')
		}
		line = append(line, w.cols[i].key...)
		var err error
		if line, err = w.cols[i].appendValue(line, v); err != nil {
			return nil, fmt.Errorf("table %q, column %q: %w", w.db+"."+w.table, w.cols[i].name, err)
		}
	}
	line = append(line, '}', '\n')
	if w.opt.RowsPerFile != 0 && datafile.KeyHash(sqlvalue.Literals(row), w.keyCols)%w.opt.RowsPerFile == 0 {
		// A new file starts only if another row arrives: the last row of a
		// table that ends a file must not leave an empty one behind.
		w.nextNew = true
	}
	w.buf = line[:0]
	return line, nil
}

// Write implements RowWriter.
func (w *jsonlRowWriter) Write(row []sqlvalue.Value) error {
	if w.err != nil {
		return w.err
	}
	// cut is set by the row before this one, whose hash ended its file; line
	// sets nextNew for the row after this one.
	cut := w.nextNew
	w.nextNew = false
	line, err := w.line(row)
	if err != nil {
		w.err = err
		return err
	}
	if cut {
		if err := w.closeFile(); err != nil {
			w.err = err
			return err
		}
	}
	if w.file == nil {
		if err := w.openFile(); err != nil {
			w.err = err
			return err
		}
	}
	if _, err := w.file.bw.Write(line); err != nil {
		w.err = err
		return err
	}
	return nil
}

// Close implements RowWriter. A table without rows gets one empty file.
func (w *jsonlRowWriter) Close() error {
	if w.err == nil && w.file == nil {
		if err := w.openFile(); err != nil {
			w.err = err
		}
	}
	if err := w.closeFile(); err != nil && w.err == nil {
		w.err = err
	}
	return w.err
}

// appendValue writes v as JSON in the format of the column c.
func (c jsonlCol) appendValue(dst []byte, v sqlvalue.Value) ([]byte, error) {
	if v.IsNull() {
		return append(dst, "null"...), nil
	}
	// The server may have replaced bytes its character set has no character
	// for; writing the replacement would lose the value.
	if cs, lost := v.LostOriginal(); lost {
		return nil, fmt.Errorf("a value has bytes that character set %s has no character for, and the server did not return them in hex: the hex is larger than max_allowed_packet", cs)
	}
	if _, cs, ok := v.Original(); ok {
		return nil, fmt.Errorf("a value has bytes that character set %s has no character for, which JSON Lines cannot write without losing them", cs)
	}
	raw := v.Bytes()
	switch c.kind {
	case jsonKindHex:
		return appendHexString(dst, raw), nil
	case jsonKindBit:
		return appendJSONText(dst, []byte(new(big.Int).SetBytes(raw).Text(10)))
	case jsonKindDecimalString:
		return appendJSONText(dst, raw)
	case jsonKindNumber:
		if v.IsNegativeZero() {
			return append(dst, "-0.0"...), nil
		}
		if isJSONNumber(raw) {
			return append(dst, raw...), nil
		}
		// A ZEROFILL column and YEAR 0 print with leading zeros, which JSON
		// numbers do not allow.
		canon, ok := canonicalNumber(raw)
		if !ok {
			return nil, errors.New("a value is not a JSON number")
		}
		return append(dst, canon...), nil
	default:
		return appendJSONText(dst, raw)
	}
}

// appendJSONText writes raw as a JSON string after checking that it is UTF-8.
func appendJSONText(dst, raw []byte) ([]byte, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("a value is not valid UTF-8")
	}
	return appendJSONString(dst, raw), nil
}

const hexUpper = "0123456789ABCDEF"

// appendHexString writes b as a JSON string of uppercase hex digits.
func appendHexString(dst, b []byte) []byte {
	dst = append(dst, '"')
	for _, c := range b {
		dst = append(dst, hexUpper[c>>4], hexUpper[c&0x0f])
	}
	return append(dst, '"')
}

// appendJSONString writes raw, which must be valid UTF-8, as a JSON string.
// Quotes, backslashes and control characters are escaped; non-ASCII bytes stay
// as UTF-8.
func appendJSONString(dst, raw []byte) []byte {
	dst = append(dst, '"')
	for _, c := range raw {
		switch c {
		case '"':
			dst = append(dst, '\\', '"')
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\b':
			dst = append(dst, '\\', 'b')
		case '\f':
			dst = append(dst, '\\', 'f')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '\t':
			dst = append(dst, '\\', 't')
		default:
			if c < 0x20 {
				dst = append(dst, '\\', 'u', '0', '0', hexLower[c>>4], hexLower[c&0x0f])
			} else {
				dst = append(dst, c)
			}
		}
	}
	return append(dst, '"')
}

const hexLower = "0123456789abcdef"

// canonicalNumber writes a number that MySQL printed with leading zeros in its
// integer part (ZEROFILL, or YEAR 0000) as JSON allows it: without those zeros.
// ok is false when removing them does not give a JSON number.
func canonicalNumber(raw []byte) (canon []byte, ok bool) {
	i := 0
	neg := len(raw) > 0 && raw[0] == '-'
	if neg {
		i = 1
	}
	start := i
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
	}
	if i == start {
		return nil, false
	}
	digits := raw[start:i]
	for len(digits) > 1 && digits[0] == '0' {
		digits = digits[1:]
	}
	out := make([]byte, 0, len(raw))
	if neg {
		out = append(out, '-')
	}
	out = append(out, digits...)
	out = append(out, raw[i:]...)
	if !isJSONNumber(out) {
		return nil, false
	}
	return out, true
}

// isJSONNumber reports whether raw is one JSON number token (RFC 8259): no
// leading zero, no leading '+', no NaN or Infinity.
func isJSONNumber(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	i := 0
	if raw[i] == '-' {
		i++
	}
	if i == len(raw) {
		return false
	}
	if raw[i] == '0' {
		i++
	} else if raw[i] >= '1' && raw[i] <= '9' {
		for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < len(raw) && raw[i] == '.' {
		i++
		start := i
		for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	if i < len(raw) && (raw[i] == 'e' || raw[i] == 'E') {
		i++
		if i < len(raw) && (raw[i] == '+' || raw[i] == '-') {
			i++
		}
		start := i
		for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	return i == len(raw)
}
