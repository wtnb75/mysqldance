package writer

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"mysqldance/internal/datafile"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// MySQL writes MySQL 8.0-style SQL files.
type MySQL struct {
	data               datafile.Options
	keepDefiner        bool
	sqlSecurityInvoker bool
	noTransaction      bool
	mark               string // the masked-output line (B-175), or ""
}

// NewMySQL returns a MySQL writer. opt controls the INSERT statements and the
// splitting of large tables.
func NewMySQL(opt datafile.Options) *MySQL { return &MySQL{data: opt} }

// WithKeepDefiner sets whether views, routines, events and triggers keep the
// DEFINER clause as SHOW CREATE returned it (--definer=keep, B-111). The default
// removes it. It returns m.
func (m *MySQL) WithKeepDefiner(keep bool) *MySQL {
	m.keepDefiner = keep
	return m
}

// WithSQLSecurityInvoker sets whether views and routines are written with SQL
// SECURITY INVOKER whatever the server returned (--sql-security=invoker, B-112).
// The default leaves SQL SECURITY as SHOW CREATE returned it. It returns m.
func (m *MySQL) WithSQLSecurityInvoker(invoker bool) *MySQL {
	m.sqlSecurityInvoker = invoker
	return m
}

// WithTransaction sets whether the statements of each data file are one
// transaction, between START TRANSACTION and COMMIT (B-243). That is the
// default; --no-transaction turns it off. It returns m.
func (m *MySQL) WithTransaction(wrap bool) *MySQL {
	m.noTransaction = !wrap
	return m
}

// SetMarker implements Marked.
func (m *MySQL) SetMarker(mark string) { m.mark = mark }

// definer applies the DEFINER setting to one CREATE statement.
func (m *MySQL) definer(create string) string {
	if m.keepDefiner {
		return create
	}
	return schemafile.StripDefiner(create)
}

// NeedsDefs implements Writer.
func (m *MySQL) NeedsDefs() bool { return false }

// WriteSchema implements Writer.
func (m *MySQL) WriteSchema(w io.Writer, s Schema) error {
	tables := make([]schemafile.Table, len(s.Tables))
	applied := map[string]bool{}
	for i, t := range s.Tables {
		create := schemafile.StripAutoIncrement(t.Create)
		if cols := s.Latin1Columns[t.Name]; len(cols) > 0 {
			var err error
			if create, err = schemafile.RewriteLatin1Columns(create, cols); err != nil {
				return fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err)
			}
			applied[t.Name] = true
		}
		tables[i] = schemafile.Table{Name: t.Name, Create: create}
	}
	// A rewrite for a table that is not written would be lost without a word.
	for _, name := range slices.Sorted(maps.Keys(s.Latin1Columns)) {
		if !applied[name] && len(s.Latin1Columns[name]) > 0 {
			return fmt.Errorf("table %s has columns to rewrite to utf8mb4, but it is not in the schema", sqlvalue.QuoteIdent(name))
		}
	}
	return schemafile.Write(w, s.DB, s.CreateDatabase, tables, m.mark)
}

// WriteViews implements ViewWriter. The views are in their own file, after the
// routines, because CREATE VIEW fails when the view calls a stored function that
// does not exist yet (B-116). As for the other objects, the DEFINER clause is
// removed unless --definer=keep.
func (m *MySQL) WriteViews(w io.Writer, s Schema) error {
	byName := make(map[string]schemafile.View, len(s.Views))
	names := make([]string, len(s.Views))
	for i, v := range s.Views {
		byName[v.Name] = v
		names[i] = v.Name
		// Files restore in file name order, and no order is kept between the
		// files of two databases, so say what the view needs (B-023). Always
		// warn, whatever the file order: the restore target is unknown (R-151).
		// The SQLite and PostgreSQL writers leave out a view that reads
		// another database, with a warning of their own (R-152).
		for _, db := range v.Reads {
			emit(s.Warn, []Warning{{Message: fmt.Sprintf("view %s reads database %s: it must be restored before this one (files restore in file name order), or the CREATE VIEW fails",
				sqlvalue.QuoteIdent(v.Name), sqlvalue.QuoteIdent(db))}})
		}
	}
	ordered := make([]schemafile.View, 0, len(s.Views))
	for _, n := range schemafile.OrderViews(names, s.ViewDeps) {
		v := byName[n]
		create := m.definer(v.Create)
		if m.sqlSecurityInvoker {
			var err error
			if create, err = schemafile.ViewSecurityInvoker(create); err != nil {
				return fmt.Errorf("view %s: %w", sqlvalue.QuoteIdent(v.Name), err)
			}
		}
		ordered = append(ordered, schemafile.View{Name: v.Name, Create: create})
	}
	return schemafile.WriteViews(w, s.DB, ordered, m.mark)
}

// WriteRoutines implements RoutineWriter. The DEFINER clause is removed, as for
// views and triggers, so the routines belong to the restoring user. A routine
// with SQL SECURITY DEFINER then runs with that user's privileges.
func (m *MySQL) WriteRoutines(w io.Writer, s Schema) error {
	routines := make([]schemafile.Routine, len(s.Routines))
	refs := make([]bodyRef, len(s.Routines))
	for i, r := range s.Routines {
		r.Create = m.definer(r.Create)
		if m.sqlSecurityInvoker {
			create, err := schemafile.RoutineSecurityInvoker(r.Create)
			if err != nil {
				return fmt.Errorf("routine %s: %w", sqlvalue.QuoteIdent(r.Name), err)
			}
			r.Create = create
		}
		routines[i] = r
		refs[i] = bodyRef{strings.ToLower(r.Type), r.Name, r.Create, r.SQLMode}
	}
	warnDBInBodies(s, refs)
	return schemafile.WriteRoutines(w, s.DB, routines, m.mark)
}

// WriteEvents implements EventWriter. The DEFINER clause is removed, as for
// views, triggers and routines, so the events belong to the restoring user.
func (m *MySQL) WriteEvents(w io.Writer, s Schema) error {
	events := make([]schemafile.Event, len(s.Events))
	refs := make([]bodyRef, len(s.Events))
	for i, e := range s.Events {
		e.Create = m.definer(e.Create)
		events[i] = e
		refs[i] = bodyRef{"event", e.Name, e.Create, e.SQLMode}
	}
	warnDBInBodies(s, refs)
	return schemafile.WriteEvents(w, s.DB, events, m.mark)
}

// WriteTriggers implements TriggerWriter. The DEFINER clause is removed, as for
// views, so the triggers belong to the restoring user and the name of the
// dumping user stays out of the output. The database name is removed from the
// trigger and table names too (MariaDB and 5.7 return them as written), so the
// dump restores under another database name.
func (m *MySQL) WriteTriggers(w io.Writer, s Schema) error {
	triggers := make([]schemafile.Trigger, len(s.Triggers))
	refs := make([]bodyRef, len(s.Triggers))
	for i, t := range s.Triggers {
		create, err := schemafile.StripTriggerDB(m.definer(t.Create), s.DB)
		if err != nil {
			return fmt.Errorf("trigger %s: %w", sqlvalue.QuoteIdent(t.Name), err)
		}
		t.Create = create
		triggers[i] = t
		// The heading is already stripped, so only a name in the body counts.
		refs[i] = bodyRef{"trigger", t.Name, t.Create, t.SQLMode}
	}
	warnDBInBodies(s, refs)
	return schemafile.WriteTriggers(w, s.DB, triggers, m.mark)
}

// bodyRef is a trigger, routine or event as it is written: its kind (trigger,
// function, procedure, event), name, CREATE statement and the sql_mode it was
// created under.
type bodyRef struct{ kind, name, create, sqlMode string }

// warnDBInBodies warns, once per object, about each of refs whose statement
// names the dumped database s.DB (B-154). Only the heading of a trigger is
// rewritten (StripTriggerDB), so such a name in a body stays and keeps pointing
// at the original database when the dump is restored under another name. Views
// are left out: SHOW CREATE VIEW qualifies every table with its database, so
// every view would warn. The warnings come in the order kind, then name,
// whatever the order the objects are written in.
func warnDBInBodies(s Schema, refs []bodyRef) {
	if s.Warn == nil {
		return
	}
	var hits []bodyRef
	for _, r := range refs {
		if schemafile.MentionsDB(r.create, s.DB, r.sqlMode, s.FoldCase) {
			hits = append(hits, r)
		}
	}
	slices.SortFunc(hits, func(a, b bodyRef) int {
		return cmp.Or(strings.Compare(a.kind, b.kind), strings.Compare(a.name, b.name))
	})
	for _, h := range hits {
		s.Warn(Warning{Message: fmt.Sprintf("%s %s may refer to database %s by name in its body: restored under another database name, it keeps pointing at the original database",
			h.kind, sqlvalue.QuoteIdent(h.name), sqlvalue.QuoteIdent(s.DB))})
	}
}

// NewRowWriter implements Writer. Each value is rendered as a MySQL literal
// when its row arrives; the split and the INSERT boundaries are decided on the
// rendered text of that row and the bytes since the previous cut (see
// datafile.Write), so no row is held.
//
// A value that kept its original bytes (B-233) is written as a hex literal with
// its character set (sqlvalue.Value.OutputLiteral); the writer counts them per
// column and reports them as Warnings (B-234).
func (m *MySQL) NewRowWriter(db string, t source.TableInfo, open OpenFile) (RowWriter, error) {
	w := &mysqlRowWriter{db: db, table: t.Name, columns: t.Columns, hex: make([]int, len(t.Columns)), charsets: make([]string, len(t.Columns))}
	sw := newStreamWriter(t, open, datafile.HeaderMarked(db, m.mark), "", sqlvalue.QuoteIdent, m.data, w.literals)
	if !m.noTransaction {
		sw.stream.WrapStatements("START TRANSACTION;\n", "COMMIT;\n")
	}
	w.RowWriter = sw
	return w, nil
}

// mysqlRowWriter wraps the stream writer of the MySQL writer. It counts, for
// each column, the values written as a hex literal with a character set.
type mysqlRowWriter struct {
	RowWriter
	db       string
	table    string
	columns  []sqlvalue.Column
	hex      []int
	charsets []string
}

func (w *mysqlRowWriter) literals(row []sqlvalue.Value) ([]string, error) {
	for i, v := range row {
		// Without the bytes there is no literal that restores the value (B-278). The
		// message holds no value, not even the key of the row.
		if cs, lost := v.LostOriginal(); lost && i < len(w.columns) {
			return nil, fmt.Errorf("table %q, column %q: a value has bytes that character set %s has no character for, "+
				"and the server did not return them in hex: the hex is larger than max_allowed_packet. "+
				"Raise max_allowed_packet on the server to more than twice the size of the value, then run again",
				w.db+"."+w.table, w.columns[i].Name, cs)
		}
		if orig, cs, ok := v.Original(); ok && len(orig) > 0 && i < len(w.hex) {
			w.hex[i]++
			w.charsets[i] = cs
		}
	}
	return sqlvalue.Literals(row), nil
}

// Warnings implements Warner: one INFO per column that had values written as a
// hex literal, in column order. It names the column and the count, never a value.
func (w *mysqlRowWriter) Warnings() []Warning {
	var out []Warning
	for i, n := range w.hex {
		if n == 0 {
			continue
		}
		out = append(out, Warning{Table: w.table, Info: true, Message: fmt.Sprintf(
			"column %s has %d %s with bytes that character set %s has no character for; they are written as _%s X'..' hex literals so the restore gives the bytes back",
			sqlvalue.QuoteIdent(w.columns[i].Name), n, valueNoun(n), w.charsets[i], w.charsets[i])})
	}
	return out
}
