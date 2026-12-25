package writer

import (
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// SQLite writes SQL files for SQLite. The files of one MySQL database restore
// into one SQLite database, e.g. `cat out/mydb.*.sql | sqlite3 mydb.db`: there
// is no CREATE DATABASE or USE, and the table definitions are built from the
// catalog structure (Schema.Defs), not from MySQL's SHOW CREATE text.
//
// What SQLite cannot represent is reported through Schema.Warn, never dropped
// silently: generated columns, ON UPDATE CURRENT_TIMESTAMP, default
// expressions, FULLTEXT and SPATIAL indexes, expression indexes, CHECK
// constraints, foreign keys into another database, and the views that cannot
// be converted (sqliteview.go).
type SQLite struct {
	data    datafile.Options
	replace bool   // --replace-unmappable
	mark    string // the masked-output line (B-175), or ""
}

// NewSQLite returns a SQLite writer. opt controls the INSERT statements and the
// splitting of large tables.
func NewSQLite(opt datafile.Options) *SQLite { return &SQLite{data: opt} }

// WithReplaceUnmappable sets --replace-unmappable and returns s: a value that
// kept its original bytes (B-233) is written as "?" with a warning, instead of
// stopping the dump (B-235).
func (s *SQLite) WithReplaceUnmappable(replace bool) *SQLite {
	s.replace = replace
	return s
}

// NeedsDefs implements Writer.
func (s *SQLite) NeedsDefs() bool { return true }

const (
	sqlitePragma     = "PRAGMA foreign_keys=OFF;\n"
	sqliteDataFooter = "COMMIT;\n"
	// d1Pragma starts the one file of --target d1: foreign key checks are
	// deferred to the end of the transaction (design 24.2).
	d1Pragma = "PRAGMA defer_foreign_keys=on;\n"
	// d1MaxInsertBytes is Cloudflare D1's limit on one SQL statement; a
	// statement must be under it (design 24.1).
	d1MaxInsertBytes = 100000
)

// SetMarker implements Marked.
func (s *SQLite) SetMarker(mark string) { s.mark = mark }

// dataHeader is the header of a data file: the pragma, the mark line, BEGIN.
func (s *SQLite) dataHeader() string {
	return sqlitePragma + datafile.MarkLine(s.mark) + "BEGIN;\n"
}

// foldSQLiteASCII folds only ASCII A-Z to a-z: SQLite compares identifiers
// without regard to ASCII case and tells non-ASCII characters apart.
func foldSQLiteASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// WriteSchema implements Writer. Tables come in the order of s.Tables, each
// followed by its indexes; foreign keys are part of the table, which SQLite
// accepts before the referenced table exists.
func (s *SQLite) WriteSchema(w io.Writer, sc Schema) error {
	return writeSQLiteSchema(w, s.mark, sqlitePragma, sc)
}

// writeSQLiteSchema writes the SQLite schema of sc after header, with mark as
// the masked-output line. D1 writes the same schema with its own header.
func writeSQLiteSchema(w io.Writer, mark, header string, sc Schema) error {
	var out strings.Builder
	out.WriteString(header)
	out.WriteString(datafile.MarkLine(mark))
	// Reported only once the schema is written, so a failed run says nothing
	// about a file that was not produced.
	var warnings warnList

	// SQLite keeps tables and indexes in one namespace, ignoring ASCII case.
	// Table names are unique in lower case here: dump rejects file names that
	// collide in case (R-053).
	taken := make(map[string]string, len(sc.Tables))
	for _, t := range sc.Tables {
		key := foldSQLiteASCII(t.Name)
		if prev, dup := taken[key]; dup {
			// SQLite tells ASCII table names apart without regard to case. For
			// SQLite the dump rejects such tables as file names that collide
			// (R-053); D1 has one file and no such file name, so it is refused
			// here.
			return fmt.Errorf("table %s collides with %s: SQLite names are not case-sensitive", sqlvalue.QuoteIdent(t.Name), prev)
		}
		taken[key] = "table " + sqlvalue.QuoteIdent(t.Name)
	}
	for _, t := range sc.Tables {
		def, ok := sc.Defs[t.Name]
		if !ok {
			return fmt.Errorf("table %s: no table definition was read", sqlvalue.QuoteIdent(t.Name))
		}
		if err := writeSQLiteTable(&out, sc.DB, t, def, sc.Defs, taken, warnings.add); err != nil {
			return fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
		}
	}
	writeViews(&out, sc, sqliteDialect, nil, nil, warnings.noTable)
	if _, err := io.WriteString(w, out.String()); err != nil {
		return err
	}
	emit(sc.Warn, warnings)
	return nil
}

func writeSQLiteTable(out *strings.Builder, db string, t source.TableInfo, def source.TableDef, defs map[string]source.TableDef,
	taken map[string]string, warnf func(table, format string, a ...any)) error {
	table := sqlvalue.QuoteIdent(t.Name)
	// warn prefixes the table; the name is an argument, never part of the format.
	warn := func(format string, a ...any) { warnf(t.Name, "table %s: "+format, append([]any{table}, a...)...) }
	// The columns written must be the ones the data files list.
	cols, err := outputColumns(t, def, warn)
	if err != nil {
		return err
	}
	written := make(map[string]bool, len(cols))
	for _, c := range cols {
		written[c.Name] = true
	}

	var lines []string
	for _, c := range cols {
		line, err := sqliteColumn(c, warn)
		if err != nil {
			return fmt.Errorf("column %s: %w", sqlvalue.QuoteIdent(c.Name), err)
		}
		lines = append(lines, line)
	}

	var indexes []string
	for _, ix := range def.Indexes {
		name := sqlvalue.QuoteIdent(ix.Name)
		if ix.Name == "PRIMARY" {
			cl, ok := indexColumns(ix, written)
			if !ok {
				return fmt.Errorf("the primary key uses a column that is not output")
			}
			if slices.ContainsFunc(ix.Parts, func(p source.IndexPart) bool { return p.Prefix }) {
				warn("index %s covers a column prefix; the whole column is indexed", name)
			}
			lines = append(lines, "PRIMARY KEY ("+cl+")")
			continue
		}
		switch {
		case ix.Kind == "FULLTEXT" || ix.Kind == "SPATIAL":
			warn("index %s (%s) is not output", name, ix.Kind)
			continue
		case slices.ContainsFunc(ix.Parts, func(p source.IndexPart) bool { return p.Column == "" }):
			warn("index %s has an expression key part and is not output", name)
			continue
		}
		cl, ok := indexColumns(ix, written)
		if !ok {
			warn("index %s uses a generated column and is not output", name)
			continue
		}
		if slices.ContainsFunc(ix.Parts, func(p source.IndexPart) bool { return p.Prefix }) {
			warn("index %s covers a column prefix; the whole column is indexed", name)
		}
		full := t.Name + "__" + ix.Name
		key := foldSQLiteASCII(full)
		if prev, dup := taken[key]; dup {
			return fmt.Errorf("the SQLite name %s of index %s is already used by %s", sqlvalue.QuoteIdent(full), name, prev)
		}
		taken[key] = "index " + name + " of table " + table
		create := "CREATE INDEX "
		if ix.Unique {
			create = "CREATE UNIQUE INDEX "
		}
		indexes = append(indexes, create+sqlvalue.QuoteIdent(full)+" ON "+table+" ("+cl+");\n")
	}

	for _, fk := range def.ForeignKeys {
		name := sqlvalue.QuoteIdent(fk.Name)
		if fk.RefSchema != db {
			warn("foreign key %s references another database and is not output", name)
			continue
		}
		if slices.ContainsFunc(fk.Columns, func(c string) bool { return !written[c] }) {
			warn("foreign key %s uses a generated column and is not output", name)
			continue
		}
		// InnoDB accepts any index on the referenced columns; SQLite needs the
		// primary key or a unique index there, or writing to the child fails with
		// "foreign key mismatch" once foreign keys are on. A parent that is not in
		// defs is not output (for example it was excluded), and a reference to it
		// would fail with "no such table" on a write to the child.
		// The lookup is an exact match on purpose, as in the PostgreSQL writer
		// (review ledger R-293, R-228).
		parent, ok := defs[fk.RefTable]
		if !ok {
			warn("foreign key %s references table %s, which is not output", name, sqlvalue.QuoteIdent(fk.RefTable))
			continue
		}
		// Checked before the key, so that a column that MySQL has a unique index
		// on is not reported as one that is not a key.
		if slices.ContainsFunc(parent.Columns, func(c source.ColumnDef) bool {
			return c.Generated && slices.Contains(fk.RefColumns, c.Name)
		}) {
			warn("foreign key %s references a generated column and is not output", name)
			continue
		}
		if !isSQLiteParentKey(parent, fk.RefColumns) {
			warn("foreign key %s is not output: its columns in %s are not the primary key or a unique index",
				name, sqlvalue.QuoteIdent(fk.RefTable))
			continue
		}
		lines = append(lines, "FOREIGN KEY ("+quoteList(fk.Columns)+") REFERENCES "+sqlvalue.QuoteIdent(fk.RefTable)+
			" ("+quoteList(fk.RefColumns)+") ON DELETE "+fk.OnDelete+" ON UPDATE "+fk.OnUpdate)
	}
	// Every CHECK is written as a constraint of the table, whether MySQL had it on
	// a column or on the table (the catalog reports both the same way).
	colByName := make(map[string]source.ColumnDef, len(cols))
	for _, c := range cols {
		colByName[strings.ToLower(c.Name)] = c
	}
	checkNames := make(map[string]bool, len(def.Checks))
	for _, ck := range def.Checks {
		name := sqlvalue.QuoteIdent(ck.Name)
		// SQLite does not tell constraint names apart, but a name that is used twice
		// in one table (ignoring case) means the catalog is not what this tool
		// understands; B-147 decided that this is an error (review ledger R-294).
		key := strings.ToLower(ck.Name)
		if checkNames[key] {
			return fmt.Errorf("two CHECK constraints are named %s", name)
		}
		checkNames[key] = true
		if !ck.Enforced {
			warn("CHECK constraint %s is not output: it is NOT ENFORCED", name)
			continue
		}
		expr, caution, reason := convertCheck(sqliteDialect, nil, ck.Clause, colByName)
		if reason != "" {
			warn("CHECK constraint %s is not output: %s", name, reason)
			continue
		}
		lines = append(lines, "CONSTRAINT "+name+" CHECK ("+expr+")")
		if len(caution) > 0 {
			warn("CHECK constraint %s is output, but its result may differ from MySQL: %s (%s)",
				name, strings.Join(caution, ", "), sqliteDialect.note)
		}
	}

	out.WriteString("CREATE TABLE " + table + " (\n  " + strings.Join(lines, ",\n  ") + "\n);\n")
	for _, ix := range indexes {
		out.WriteString(ix)
	}
	return nil
}

// sqliteColumn renders one column definition: SQLite type, NOT NULL and the
// default that can be carried over.
func sqliteColumn(c source.ColumnDef, warn func(format string, a ...any)) (string, error) {
	typ, err := sqliteType(c)
	if err != nil {
		return "", err
	}
	line := sqlvalue.QuoteIdent(c.Name) + " " + typ
	if !c.Nullable {
		line += " NOT NULL"
	}
	if c.OnUpdate {
		warn("ON UPDATE of column %s is not output", sqlvalue.QuoteIdent(c.Name))
	}
	if c.Default != nil {
		if d, ok := sqliteDefault(c); ok {
			line += " DEFAULT " + d
		} else {
			warn("default expression of column %s is not output", sqlvalue.QuoteIdent(c.Name))
		}
	}
	return line, nil
}

// isUnsigned reports whether c is an UNSIGNED number. It looks at the end of
// COLUMN_TYPE ("bigint unsigned", "int unsigned zerofill"), not anywhere in it,
// because an ENUM member may be called "unsigned".
func isUnsigned(c source.ColumnDef) bool {
	t := strings.TrimSuffix(c.Type, " zerofill")
	return strings.HasSuffix(t, " unsigned")
}

var bitWidth = regexp.MustCompile(`^bit\((\d+)\)`)

// sqliteType maps a MySQL column to the SQLite type that keeps its values
// exact: integers that fit in 64 bits stay INTEGER; DECIMAL, BIGINT UNSIGNED
// and BIT(64) are TEXT because SQLite would turn them into a lossy REAL.
func sqliteType(c source.ColumnDef) (string, error) {
	switch c.DataType {
	case "tinyint", "smallint", "mediumint", "int", "integer", "year":
		return "INTEGER", nil
	case "bigint":
		if isUnsigned(c) {
			return "TEXT", nil
		}
		return "INTEGER", nil
	case "bit":
		width := 1
		if m := bitWidth.FindStringSubmatch(c.Type); m != nil {
			width, _ = strconv.Atoi(m[1])
		}
		if width > 63 {
			return "TEXT", nil
		}
		return "INTEGER", nil
	case "decimal", "numeric":
		return "TEXT", nil
	case "float", "double", "real":
		return "REAL", nil
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob",
		"geometry", "point", "linestring", "polygon", "multipoint", "multilinestring",
		"multipolygon", "geometrycollection", "geomcollection":
		return "BLOB", nil
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext", "enum", "set", "json",
		"date", "time", "datetime", "timestamp":
		return "TEXT", nil
	}
	return "", fmt.Errorf("column type %q has no SQLite counterpart", c.Type)
}

var currentTimestamp = regexp.MustCompile(`^CURRENT_TIMESTAMP(\(\d*\))?$`)

// sqliteDefault returns the DEFAULT of c as SQLite text, or false when the
// default cannot be carried over.
func sqliteDefault(c source.ColumnDef) (string, bool) {
	d := *c.Default
	if c.DefaultExpr {
		if currentTimestamp.MatchString(strings.ToUpper(strings.TrimSpace(d))) {
			return "CURRENT_TIMESTAMP", true
		}
		return "", false
	}
	typeName := strings.ToUpper(c.DataType)
	raw := []byte(d)
	if c.DataType == "bit" {
		// The catalog shows a BIT default as b'101'.
		bits := strings.TrimSuffix(strings.TrimPrefix(d, "b'"), "'")
		n, ok := new(big.Int).SetString(bits, 2)
		if !ok {
			return "", false
		}
		raw = n.Bytes()
	} else if isUnsigned(c) {
		typeName = "UNSIGNED " + typeName
	}
	lit := sqlvalue.SQLiteLiteral(typeName, raw, false)
	if strings.HasPrefix(lit, "CAST(") {
		// A DEFAULT takes a literal or a parenthesized expression.
		lit = "(" + lit + ")"
	}
	return lit, true
}

// indexColumns renders the key parts of ix, or false if one of them is not a
// column that is output.
func indexColumns(ix source.IndexDef, written map[string]bool) (string, bool) {
	parts := make([]string, len(ix.Parts))
	for i, p := range ix.Parts {
		if !written[p.Column] {
			return "", false
		}
		parts[i] = sqlvalue.QuoteIdent(p.Column)
		if p.Desc {
			parts[i] += " DESC"
		}
	}
	return strings.Join(parts, ", "), true
}

// isSQLiteParentKey reports whether cols, in any order, are exactly the columns
// of the primary key or of a unique index of parent that the SQLite output
// carries (not FULLTEXT / SPATIAL, not an expression). The caller has already
// refused cols that name a generated column, so no index that matches has one.
// Prefixes, DESC and collations need no check: InnoDB cannot reference a prefix
// index, SQLite ignores the sort order here, and no column or index in this
// output names a collation.
func isSQLiteParentKey(parent source.TableDef, cols []string) bool {
	want := slices.Sorted(slices.Values(cols))
	return slices.ContainsFunc(parent.Indexes, func(ix source.IndexDef) bool {
		if !ix.Unique || ix.Kind == "FULLTEXT" || ix.Kind == "SPATIAL" {
			return false
		}
		names := make([]string, len(ix.Parts))
		for i, p := range ix.Parts {
			if p.Column == "" {
				return false
			}
			names[i] = p.Column
		}
		slices.Sort(names)
		return slices.Equal(names, want)
	})
}

func quoteList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = sqlvalue.QuoteIdent(n)
	}
	return strings.Join(q, ", ")
}

// NewRowWriter implements Writer. Each value is rendered as a SQLite literal
// when its row arrives; the split and the INSERT boundaries are decided on the
// rendered text of that row and the bytes since the previous cut (see
// datafile.Write). Each file runs in one transaction, so
// restoring a large table is not one commit per statement.
func (s *SQLite) NewRowWriter(db string, t source.TableInfo, open OpenFile) (RowWriter, error) {
	return newSQLiteRowWriter("sqlite", s.dataHeader(), sqliteDataFooter, s.data, 0, db, t, open, s.replace)
}

// newSQLiteRowWriter builds the row writer of SQLite and of D1. target is the
// name of the target in errors; limit > 0 is the exclusive INSERT limit of D1
// (CutBeforeRow), 0 for SQLite.
func newSQLiteRowWriter(target, header, footer string, opt datafile.Options, limit int, db string, t source.TableInfo, open OpenFile, replace bool) (*sqliteRowWriter, error) {
	rw := &sqliteRowWriter{table: t.Name, columns: t.Columns, negZero: make([]int, len(t.Columns)),
		guard: newUnmappableGuard(target, db, t, replace), insertLimit: limit}
	// The type of a column does not change, so only the FLOAT / DOUBLE columns
	// are looked at for each row.
	var floatCols []int
	for i, c := range t.Columns {
		if sqlvalue.IsFloatOrDouble(c.TypeName) {
			floatCols = append(floatCols, i)
		}
	}
	rw.RowWriter = newStreamWriter(t, open, header, footer, sqlvalue.QuoteIdent, opt,
		func(row []sqlvalue.Value) ([]string, error) {
			if err := rw.guard.check(row); err != nil {
				return nil, err
			}
			for _, i := range floatCols {
				if i < len(row) && row[i].IsNegativeZero() {
					rw.negZero[i]++
				}
			}
			return sqlvalue.SQLiteLiterals(row), nil
		})
	return rw, nil
}

// sqliteRowWriter counts the -0 of each FLOAT / DOUBLE column. SQLite stores a
// whole-number value of a REAL column as an integer, which drops the sign, so
// no spelling of the literal brings -0 back (B-093); it is reported instead.
// For D1 (insertLimit > 0) it also words the error of a row that cannot fit in
// one INSERT statement, with the key of the row and never its values.
type sqliteRowWriter struct {
	RowWriter
	table       string
	columns     []sqlvalue.Column
	negZero     []int // per column
	guard       *unmappableGuard
	insertLimit int
}

// Write implements RowWriter. A row that is too large for one D1 INSERT
// statement is reported with the table, the row key and the limit; the values
// are not shown (design 24.2).
func (w *sqliteRowWriter) Write(row []sqlvalue.Value) error {
	err := w.RowWriter.Write(row)
	var too datafile.RowTooLargeError
	if err != nil && w.insertLimit > 0 && errors.As(err, &too) {
		return fmt.Errorf("table %q, %s: one row makes an INSERT statement of %d bytes, which does not fit under the %d-byte limit of --target d1; "+
			"leave the table out of the data (--exclude-table or --no-data-table) or mask the column",
			w.guard.db+"."+w.guard.table, w.guard.rowName(row), too.Bytes, too.Limit)
	}
	return err
}

// Warnings implements Warner: one warning per column that held a -0, in column
// order, then those of the values replaced by --replace-unmappable.
func (w *sqliteRowWriter) Warnings() []Warning {
	var out []Warning
	for i, n := range w.negZero {
		if n == 0 {
			continue
		}
		out = append(out, Warning{Table: w.table, Message: fmt.Sprintf(
			"column %s holds %d %s of -0, which SQLite stores as 0 (a REAL column drops the sign of -0)",
			sqlvalue.QuoteIdent(w.columns[i].Name), n, valueNoun(n))})
	}
	return append(out, w.guard.warnings()...)
}
