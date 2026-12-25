package checkrun

// The check C11 (design document, section 13.4): the values and the structure
// that --target cannot hold. The verdict is that of the writer of the dump: the
// rows are converted and the files are written as the dump does, and the output
// is thrown away (section 13.7).

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/datafile"
	"mysqldance/internal/finding"
	"mysqldance/internal/naming"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// databaseReader is what C11 reads of one database: a *source.Snapshot.
type databaseReader interface {
	Tables(ctx context.Context) ([]source.TableInfo, []source.Warning, error)
	Defs(ctx context.Context) (map[string]source.TableDef, error)
	Views(ctx context.Context) ([]schemafile.View, map[string][]string, error)
	Triggers(ctx context.Context) ([]schemafile.Trigger, error)
	Routines(ctx context.Context) ([]schemafile.Routine, error)
	Events(ctx context.Context) ([]schemafile.Event, error)
	ScanRows(ctx context.Context, t source.TableInfo, fn func(row []sqlvalue.Value) error) error
}

// conversion collects the results of C11 over the databases.
type conversion struct {
	w      writer.Writer
	target string
	noScan bool
	out    []finding.Finding
	// schemas are the databases whose definitions were read, for the constraints
	// files, which need all of them.
	schemas []writer.Schema
	// failed are the databases whose schema file the writer refused.
	failed map[string]bool
}

// conversionFindings is C11 for the databases that C14 found, in a session of
// its own each. fs are the results of the other checks. --target mysql holds
// everything, so it has no result and nothing is read.
func conversionFindings(ctx context.Context, cfg source.Config, opt Options, fs []finding.Finding) ([]finding.Finding, error) {
	c := &conversion{target: opt.Target, noScan: opt.NoScan}
	switch opt.Target {
	case source.TargetPostgres:
		c.w = writer.NewPostgres(datafile.Options{})
	case source.TargetCockroachDB:
		c.w = writer.NewCockroachDB(datafile.Options{})
	case source.TargetSQLite:
		c.w = writer.NewSQLite(datafile.Options{})
	case source.TargetD1:
		c.w = writer.NewD1(datafile.Options{})
	default:
		return nil, nil
	}
	// A version the dump refuses (C01): no query of the catalog is made.
	for _, f := range fs {
		if f.ID == "C01" && f.Severity == finding.Error {
			return nil, nil
		}
	}
	for _, f := range fs {
		if f.ID != "C14" || f.Severity != finding.OK {
			continue
		}
		s, done, err := source.OpenCheckSnapshot(ctx, cfg, f.Object, opt.Sent)
		if err != nil {
			// An account that sees the database but may not use it: the other
			// results are kept.
			err = c.unreadable(ctx, finding.Database, f.Object, "the database", err)
		} else {
			err = c.database(ctx, f.Object, s)
			done()
		}
		if err != nil {
			return nil, fmt.Errorf("database %s: %w", sqlvalue.QuoteIdent(f.Object), err)
		}
	}
	c.constraints()
	return c.out, nil
}

// refusals are the errors of the server that say the account may not read
// something.
var refusals = map[uint16]bool{
	1044: true, // access denied to a database
	1142: true, // command denied on a table
	1143: true, // command denied on a column
	1227: true, // a privilege is needed
	1370: true, // command denied on a routine
}

// broken tells whether err is a failure of the run itself (the connection, a
// cancel, a query that the server stopped), not an answer about what was read.
// Any error of the server but a refusal is one: a check that could not read, say
// because of max_execution_time, must not exit as if it had.
func broken(ctx context.Context, err error) bool {
	var ne net.Error
	var me *mysql.MySQLError
	if errors.As(err, &me) && !refusals[me.Number] {
		return true
	}
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, mysql.ErrInvalidConn) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) ||
		errors.As(err, &ne)
}

// unreadable is the result for a part of a database that could not be read, or
// the error when the check cannot go on. The part is not left out without a word.
func (c *conversion) unreadable(ctx context.Context, scope finding.Scope, object, what string, err error) error {
	if broken(ctx, err) {
		return err
	}
	c.out = append(c.out, finding.Finding{ID: "C11", Severity: finding.Unknown, Scope: scope, Object: object,
		Message: fmt.Sprintf("not checked for --target %s, since %s could not be read: %v", c.target, what, err)})
	return nil
}

// refused is the result for a schema or a constraints file that the writer
// cannot write: the dump stops there.
func (c *conversion) refused(db string, err error) {
	c.out = append(c.out, finding.Finding{ID: "C11", Severity: finding.Error, Scope: finding.Database, Object: db,
		Message:   fmt.Sprintf("a dump with --target %s stops: %v", c.target, err),
		Recommend: []string{"--target mysql"}})
}

// warn adds what the writer of db does not carry over, with the message of the dump.
func (c *conversion) warn(db string, w writer.Warning) {
	f := finding.Finding{ID: "C11", Severity: finding.Warn, Scope: finding.Database, Object: db, Message: w.Message}
	if w.Info {
		f.Severity = finding.Info
	}
	if w.Table != "" {
		f.Scope, f.Object = finding.Table, db+"."+w.Table
	}
	c.out = append(c.out, f)
}

// database checks one database: its definitions, then, for a target that cannot
// hold every value and without --no-scan, its rows.
func (c *conversion) database(ctx context.Context, db string, r databaseReader) error {
	tables, _, err := r.Tables(ctx)
	if err != nil {
		return c.unreadable(ctx, finding.Database, db, "the tables", err)
	}
	defs, err := r.Defs(ctx)
	if err != nil {
		return c.unreadable(ctx, finding.Database, db, "the table definitions", err)
	}
	if c.target == source.TargetPostgres || c.target == source.TargetCockroachDB {
		dropZeroDefaults(defs)
	}
	for i := range tables {
		if d, ok := defs[tables[i].Name]; ok {
			tables[i].Def = &d
		}
	}
	views, deps, err := r.Views(ctx)
	if err != nil {
		views, deps = nil, nil
		if err := c.unreadable(ctx, finding.Database, db, "the views", err); err != nil {
			return err
		}
	}
	triggers, err := r.Triggers(ctx)
	if err != nil {
		if err := c.unreadable(ctx, finding.Database, db, "the triggers", err); err != nil {
			return err
		}
	}
	routines, err := r.Routines(ctx)
	if err != nil {
		if err := c.unreadable(ctx, finding.Database, db, "the routines", err); err != nil {
			return err
		}
	}
	events, err := r.Events(ctx)
	if err != nil {
		if err := c.unreadable(ctx, finding.Database, db, "the events", err); err != nil {
			return err
		}
	}
	for _, o := range writer.DropUnsupported(c.w, &triggers, &routines, &events) {
		c.warn(db, writer.Warning{Table: o.Table, Message: o.Message})
	}

	schema := writer.Schema{DB: db, Tables: tables, Views: views, ViewDeps: deps, Defs: defs,
		Warn: func(w writer.Warning) { c.warn(db, w) }}
	c.schemas = append(c.schemas, schema)
	if err := c.w.WriteSchema(io.Discard, schema); err != nil {
		if c.failed == nil {
			c.failed = map[string]bool{}
		}
		c.failed[db] = true
		c.refused(db, err)
	}

	checker, ok := c.w.(writer.ValueChecker)
	if !ok || c.noScan {
		return nil
	}
	for _, t := range tables {
		if err := c.values(ctx, r, db, t, checker); err != nil {
			return err
		}
	}
	return nil
}

// values counts, per column of t, the values that the target cannot hold. A zero
// date is left to C09.
func (c *conversion) values(ctx context.Context, r databaseReader, db string, t source.TableInfo, checker writer.ValueChecker) error {
	check, err := checker.NewValueCheck(t)
	if err != nil {
		// A table the target cannot hold: WriteSchema has said so.
		if !c.failed[db] {
			c.refused(db, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t.Name), err))
		}
		return nil
	}
	counts := make([]int64, len(t.Columns))
	reasons := make([]string, len(t.Columns))
	bad := func(i int, err error) {
		reason := "a value cannot be written"
		if ve, ok := errors.AsType[*sqlvalue.ValueError](err); ok {
			if ve.ZeroDate {
				return
			}
			reason = ve.Reason
		}
		counts[i]++
		reasons[i] = reason
	}
	err = r.ScanRows(ctx, t, func(row []sqlvalue.Value) error {
		check(row, bad)
		return nil
	})
	if err != nil {
		return c.unreadable(ctx, finding.Table, db+"."+t.Name, "the rows of table "+sqlvalue.QuoteIdent(t.Name), err)
	}
	for i, n := range counts {
		if n == 0 {
			continue
		}
		c.out = append(c.out, finding.Finding{ID: "C11", Severity: finding.Error, Scope: finding.Column,
			Object: db + "." + t.Name + "." + t.Columns[i].Name,
			Message: fmt.Sprintf("%d value(s) of column %s cannot be written for --target %s: %s; a dump stops on the first",
				n, sqlvalue.QuoteIdent(t.Columns[i].Name), c.target, reasons[i]),
			Recommend: []string{"--target mysql", "--target sqlite"}})
	}
	return nil
}

// constraints writes the constraints file of every database, as the dump does
// once all of them are read, for the warnings and errors it has.
func (c *conversion) constraints() {
	cw, ok := c.w.(writer.ConstraintWriter)
	if !ok {
		return
	}
	all := make([]writer.Schema, len(c.schemas))
	for i, s := range c.schemas {
		names := make([]string, len(s.Tables))
		for j, t := range s.Tables {
			names[j] = t.Name
		}
		s.ConstraintsFile = naming.NewPlan(s.DB, names).ConstraintsFile()
		all[i] = s
	}
	for i, s := range all {
		if c.failed[s.DB] {
			continue
		}
		s.Peers = append(append([]writer.Schema{}, all[:i]...), all[i+1:]...)
		if err := cw.WriteConstraints(io.Discard, s); err != nil {
			c.refused(s.DB, err)
		}
	}
}

// dropZeroDefaults clears the DEFAULT of the date columns that is a zero date, so
// that the writer does not warn about what C09 already reports.
func dropZeroDefaults(defs map[string]source.TableDef) {
	for _, def := range defs {
		for i, col := range def.Columns {
			switch col.DataType {
			case "date", "datetime", "timestamp":
				if col.Default != nil && strings.HasPrefix(strings.TrimPrefix(*col.Default, "'"), "0000-00-00") {
					def.Columns[i].Default = nil
				}
			}
		}
	}
}
