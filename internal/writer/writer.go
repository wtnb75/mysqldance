// Package writer defines the output writer interface and its implementations.
// A writer turns the structured schema and typed record values read by
// package source into the text of the dump files for one target DBMS.
package writer

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"mysqldance/internal/datafile"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// Schema is everything the schema file of one database is made of, as read
// from the source: nothing in it is yet adapted to a target DBMS. The table
// and view definitions (Create) are still MySQL SHOW CREATE text; a writer for
// another DBMS builds its own definitions from the structure in Defs.
type Schema struct {
	DB             string
	CreateDatabase string
	Tables         []source.TableInfo
	Views          []schemafile.View
	// ViewDeps maps a view to the views it depends on.
	ViewDeps map[string][]string
	// Triggers are the triggers of the database in the order to create them
	// in. Like the views, they are still MySQL SHOW CREATE text.
	Triggers []schemafile.Trigger
	// Routines are the stored procedures and functions of the database, in the
	// order to create them in. They are MySQL SHOW CREATE text as well.
	Routines []schemafile.Routine
	// Events are the events of the database, in the order to create them in.
	// They are MySQL SHOW CREATE text as well.
	Events []schemafile.Event
	// Defs is the structure of each table by name. It is set only for a writer
	// whose NeedsDefs is true.
	Defs map[string]source.TableDef
	// ConstraintsFile is the name of this database's constraints file, and Peers
	// are the other databases of the run (their DB, Tables, Defs and
	// ConstraintsFile only). Both are set only for a ConstraintWriter, so it can
	// put a foreign key between two databases in the file that runs last.
	ConstraintsFile string
	Peers           []Schema
	// Latin1Columns (B-127), by table name, are the columns whose declaration the
	// MySQL writer makes utf8mb4 (--latin1-as: their values are written as
	// UTF-8). Only the MySQL writer reads it; the SQLite and PostgreSQL writers
	// build their definitions from Defs and need no rewrite. A table or column
	// that is not in the schema is an error.
	Latin1Columns map[string][]schemafile.ColumnRewrite
	// FoldCase is true when the server compares database and table names without
	// regard to case (lower_case_table_names is not 0).
	FoldCase bool
	// Warn receives a Warning for each thing the writer could not carry over
	// to its target. nil discards them.
	Warn func(Warning)
}

// SingleFile is implemented by a writer whose output of one database is one
// file instead of a schema file and data files: the schema followed by the data
// of every table, in table-name order. WriteSchema writes the start of that
// file (its PRAGMAs and the schema); the row writers write only the INSERT
// statements of their table, with no header or footer. dump joins the parts
// into the one file before the commit (Cloudflare D1, B-258).
type SingleFile interface {
	// SingleFileSuffix returns the suffix of the file name, with its dot.
	SingleFileSuffix() string
}

// JSONLWriter is implemented by the writer of --format jsonl (B-256): the
// schema file is <db>.00-schema.json and the data files are
// <db>.10-data.<table>[.NNNN].jsonl. dump names the files by that format and
// refuses the options not yet supported with it.
type JSONLWriter interface {
	JSONL()
}

// OpenFile opens the next data file of a table. The writer closes every file it
// opens, and reports the error of the close.
type OpenFile func() (io.WriteCloser, error)

// RowWriter receives the rows of one table, one at a time and already in
// output order, and writes them to its data files as they arrive.
type RowWriter interface {
	// Write renders and writes one row.
	Write(row []sqlvalue.Value) error
	// Close ends the last file. It must be called once, also after a failed
	// Write, so that the open file is closed. A table without rows still gets
	// one file.
	Close() error
}

// Warner is implemented by a RowWriter that has something to say about the
// rows it wrote, which package dump asks for after Close. The warnings depend
// only on the data, so they are the same on every run.
type Warner interface {
	Warnings() []Warning
}

// Writer renders a dump for one target DBMS. File names, staging and removal
// of stale files are not its concern; package dump owns them.
type Writer interface {
	// NeedsDefs reports whether WriteSchema builds the table definitions from
	// Schema.Defs, which costs extra catalog queries. A writer that passes the
	// MySQL definitions through returns false.
	NeedsDefs() bool
	// WriteSchema writes the schema file of one database.
	WriteSchema(w io.Writer, s Schema) error
	// NewRowWriter starts the data files of a table. The rows are not held: a
	// file is opened (through open) when its first row arrives, and the number
	// of files is known only after Close. Each writer owns its split policy.
	// The error is a table-level problem found before any row (a table the
	// target cannot hold); a bad row is reported by Write.
	NewRowWriter(db string, t source.TableInfo, open OpenFile) (RowWriter, error)
}

// ValueChecker is implemented by a writer whose target cannot hold every value
// (mysqldance check, C11). NewValueCheck returns a function that converts a row
// of t as the data files do and calls bad for each column whose value cannot be
// converted, with the error that would stop the dump. The error of NewValueCheck
// is a table the target cannot hold. A value with original bytes (B-233) is not
// looked at here: that is C17.
type ValueChecker interface {
	NewValueCheck(t source.TableInfo) (func(row []sqlvalue.Value, bad func(column int, err error)), error)
}

// Omitted is an object that a writer cannot carry over, with the message of the
// dump and its log attributes besides the database.
type Omitted struct {
	Table, Message string
	Attrs          []any
}

// DropUnsupported removes the triggers, routines and events that w cannot write
// from their lists, and returns one Omitted for each, so none is left out without
// a word.
func DropUnsupported(w Writer, triggers *[]schemafile.Trigger, routines *[]schemafile.Routine, events *[]schemafile.Event) []Omitted {
	var out []Omitted
	if _, ok := w.(TriggerWriter); !ok {
		for _, t := range *triggers {
			out = append(out, Omitted{Table: t.Table, Message: fmt.Sprintf("trigger %s on table %s is not output",
				sqlvalue.QuoteIdent(t.Name), sqlvalue.QuoteIdent(t.Table)),
				Attrs: []any{"table", t.Table, "trigger", t.Name}})
		}
		*triggers = nil
	}
	if _, ok := w.(RoutineWriter); !ok {
		for _, r := range *routines {
			out = append(out, Omitted{Message: fmt.Sprintf("%s %s is not output", strings.ToLower(r.Type), sqlvalue.QuoteIdent(r.Name)),
				Attrs: []any{"routine", r.Name, "type", r.Type}})
		}
		*routines = nil
	}
	if _, ok := w.(EventWriter); !ok {
		for _, ev := range *events {
			out = append(out, Omitted{Message: fmt.Sprintf("event %s is not output", sqlvalue.QuoteIdent(ev.Name)),
				Attrs: []any{"event", ev.Name}})
		}
		*events = nil
	}
	return out
}

// Marked is implemented by a writer that records the masked-output marker
// (B-175, B-299). mark is the whole line without its newline; "" resets it to
// no marking, which leaves the output as it is without masking. Every SQL
// writer of this package puts the line at the top of every file it writes,
// right after the header settings (the session settings of the file). JSONL
// writes no line: schema.json gets a "masked" object with the rules hash and
// salt fingerprint of mark, and its data files carry no marker.
type Marked interface {
	SetMarker(mark string)
}

// Warning is a message about something that was not carried over. Table is the
// table it concerns, or empty when it concerns no one table (a view, say).
type Warning = source.Warning

// warnList collects what a writer could not carry over, to be reported once the
// output is written.
type warnList []Warning

// add records a warning about table, which is empty for one that has no table.
func (w *warnList) add(table, format string, a ...any) {
	*w = append(*w, Warning{Table: table, Message: fmt.Sprintf(format, a...)})
}

// noTable is add for a warning that concerns no one table.
func (w *warnList) noTable(format string, a ...any) { w.add("", format, a...) }

// emit passes each warning to warn, if there is one.
func emit(warn func(Warning), ws []Warning) {
	if warn == nil {
		return
	}
	for _, w := range ws {
		warn(w)
	}
}

// outputColumns returns the columns of def that are written (all but the
// generated ones) and checks that they are the columns the data files carry.
func outputColumns(t source.TableInfo, def source.TableDef, warn func(format string, a ...any)) ([]source.ColumnDef, error) {
	var cols []source.ColumnDef
	for _, c := range def.Columns {
		if c.Generated {
			if warn != nil {
				warn("generated column %s is not output", sqlvalue.QuoteIdent(c.Name))
			}
			continue
		}
		cols = append(cols, c)
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("no column can be output")
	}
	if len(cols) != len(t.Columns) {
		return nil, fmt.Errorf("the definition has %d columns but the data has %d", len(cols), len(t.Columns))
	}
	for i, c := range cols {
		if c.Name != t.Columns[i].Name {
			return nil, fmt.Errorf("column %d is %s in the definition but %s in the data",
				i+1, sqlvalue.QuoteIdent(c.Name), sqlvalue.QuoteIdent(t.Columns[i].Name))
		}
	}
	return cols, nil
}

// EventWriter is implemented by a writer that can carry events over to its
// target. dump writes the result to the database's events file
// (naming.EventsFile), which sorts after every data file, the routines file and
// the triggers file. For a writer without it, dump warns about each event
// instead of dropping it silently.
type EventWriter interface {
	// WriteEvents writes the events file of one database.
	WriteEvents(w io.Writer, s Schema) error
}

// RoutineWriter is implemented by a writer that can carry stored procedures and
// functions over to its target. dump writes the result to the database's
// routines file (naming.RoutinesFile), which sorts after every data file and
// before the triggers file. For a writer without it, dump warns about each
// routine instead of dropping it silently.
type RoutineWriter interface {
	// WriteRoutines writes the routines file of one database.
	WriteRoutines(w io.Writer, s Schema) error
}

// ViewWriter is implemented by a writer whose views go to a file of their own
// (naming.ViewsFile), which sorts after every data file and the routines file
// and before the triggers file: CREATE VIEW fails when the view calls a stored
// function that does not exist yet. A writer without it keeps its views in the
// schema file (WriteSchema).
type ViewWriter interface {
	// WriteViews writes the views file of one database.
	WriteViews(w io.Writer, s Schema) error
}

// TriggerWriter is implemented by a writer that can carry triggers over to its
// target. dump writes the result to the database's triggers file
// (naming.TriggersFile), which sorts after every data file, so loading the rows
// fires no trigger. For a writer without it, dump warns about each trigger
// instead of dropping it silently.
type TriggerWriter interface {
	// WriteTriggers writes the triggers file of one database.
	WriteTriggers(w io.Writer, s Schema) error
}

// ConstraintWriter is implemented by a writer whose target needs some
// definitions after all rows are loaded (foreign keys, which the files of
// different tables could otherwise violate in any order). dump writes the
// result to the database's constraints file (naming.ConstraintsFile), which
// sorts after every data file. A writer without it produces no such file. dump
// stages the files once every database is read, and passes the other databases
// as Schema.Peers, so a definition that reaches into another database can go to
// the file that runs last.
type ConstraintWriter interface {
	// WriteConstraints writes the constraints file of one database.
	WriteConstraints(w io.Writer, s Schema) error
}

// streamWriter is the RowWriter of the writers whose data files are INSERT
// statements: it renders each row with literal and passes it to a
// datafile.Stream, which cuts statements and files by row content.
type streamWriter struct {
	stream  *datafile.Stream
	literal func([]sqlvalue.Value) ([]string, error)
}

// newStreamWriter returns a RowWriter for t. header and footer surround every
// file and quote renders identifiers (see datafile.WriteStatements).
func newStreamWriter(t source.TableInfo, open OpenFile, header, footer string, quote func(string) string,
	opt datafile.Options, literal func([]sqlvalue.Value) ([]string, error)) *streamWriter {
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = c.Name
	}
	return &streamWriter{
		stream:  datafile.NewStream(open, header, footer, quote, t.Name, cols, t.ListColumns, keyColumns(t), opt),
		literal: literal,
	}
}

func (w *streamWriter) Write(row []sqlvalue.Value) error {
	lit, err := w.literal(row)
	if err != nil {
		return err
	}
	return w.stream.Add(lit)
}

func (w *streamWriter) Close() error { return w.stream.Close() }

// keyColumns returns the indexes in a row of the columns the rows of t are
// ordered by, or nil when t has no such key or a key column is not part of the
// row (a generated column), in which case the whole row is used. Then updating
// any column of a row can move a file boundary (see datafile.Split).
func keyColumns(t source.TableInfo) []int {
	idx := make([]int, 0, len(t.OrderBy))
	for _, k := range t.OrderBy {
		at := slices.IndexFunc(t.Columns, func(c sqlvalue.Column) bool { return c.Name == k })
		if at < 0 {
			return nil
		}
		idx = append(idx, at)
	}
	return idx
}
