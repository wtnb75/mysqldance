package source

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// errTableAccessDenied is MySQL error 1142 (ER_TABLEACCESS_DENIED_ERROR), which
// SHOW CREATE VIEW returns for a view the account has no SHOW VIEW privilege on.
const errTableAccessDenied = 1142

// catalogFindings runs the checks of mysqldance check that read the catalog of
// one database (design document, section 13.4): C04 (the definition of the
// views), C05 (the columns and the triggers the account may read), C06 (tables
// that are not InnoDB), C07 (objects of a type that cannot be dumped), C13
// (large tables without a key), C16 (character sets and collations), C09
// (the zero dates of the columns), C12 (latin1 columns with bytes that are not
// ASCII) and C17 (codes that a character set has no character for). C09, C12 and
// C17 are the ones that read rows (rowFindings). Where
// the dump stops at the first problem, this collects every one. It sends reads
// only, and takes no lock and no snapshot: s is the connection of the check with
// the name of the database, not an opened snapshot.
//
// The Object of a result is "database.name", so that two databases do not
// confuse the check (R-268 in docs/review-decisions.md).
func (s *Snapshot) catalogFindings(ctx context.Context, opt InspectOptions) ([]finding.Finding, error) {
	list, err := s.queryTables(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].name < list[j].name })

	var views, tables []string
	var engines []engineRow
	for _, r := range list {
		switch r.typ {
		case "VIEW":
			views = append(views, r.name)
		case "BASE TABLE":
			tables = append(tables, r.name)
			engines = append(engines, engineRow{schema: s.name, table: r.name, engine: r.engine})
		}
	}

	var out []finding.Finding
	vfs, err := s.viewFindings(ctx, views)
	if err != nil {
		return nil, err
	}
	out = append(out, s.qualify(vfs)...)

	cfs, err := s.columnFindings(ctx, tables)
	if err != nil {
		return nil, err
	}
	out = append(out, s.qualify(cfs)...)
	tfs, err := s.triggerFindings(ctx)
	if err != nil {
		return nil, err
	}
	out = append(out, tfs...)

	out = append(out, lockFindings(s.dialect, s.noLock, engines)...)
	out = append(out, s.qualify(tableTypeFindings(list))...)

	sfs, err := s.structureFindings(ctx, list, tables)
	if err != nil {
		return nil, err
	}
	out = append(out, sfs...)
	// Kept for C10, which looks at the names of every database together.
	s.baseTables = tables

	// C09: the default is read from the catalog, so it is checked also with
	// --no-scan; the values need a pass over the rows.
	zfs, err := s.zeroDefaultFindings(ctx, tables, opt)
	if err != nil {
		return nil, err
	}
	out = append(out, s.qualify(zfs)...)
	rfs, err := s.rowFindings(ctx, tables, opt)
	if err != nil {
		return nil, err
	}
	return append(out, s.qualify(rfs)...), nil
}

// rowFindings runs the checks that read the rows of the tables (base tables,
// sorted by name): C09, C12 and C17. With --no-scan it sends nothing.
func (s *Snapshot) rowFindings(ctx context.Context, tables []string, opt InspectOptions) ([]finding.Finding, error) {
	if opt.NoScan {
		return nil, nil
	}
	var out []finding.Finding
	for _, check := range []func(context.Context, []string, InspectOptions) ([]finding.Finding, error){
		s.zeroDateFindings, s.latin1Findings, s.unassignedFindings,
	} {
		fs, err := check(ctx, tables, opt)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	return out, nil
}

// lockFindings is the check C06 as `check` words it. A dialect without a
// global read lock (TiDB) takes none for a dump, so it has no result. With
// --no-lock the tables are read without consistency, which is a warning.
func lockFindings(d dialect, noLock bool, engines []engineRow) []finding.Finding {
	if d.noGlobalLock {
		return nil
	}
	var out []finding.Finding
	for _, f := range nonInnoDBFindings(engines) {
		if noLock {
			f.Severity = finding.Warn
			f.Message += " is not InnoDB, and with --no-lock its data is not covered by the consistent snapshot"
		} else {
			f.Message += " is not InnoDB, so a dump takes a global read lock to read it consistently"
		}
		out = append(out, f)
	}
	return out
}

// qualify puts the database in front of the Object of every result of s.
func (s *Snapshot) qualify(fs []finding.Finding) []finding.Finding {
	for i := range fs {
		fs[i].Object = s.name + "." + fs[i].Object
	}
	return fs
}

// viewFindings is the check C04 for views, sorted by name: every view whose
// definition the account may not read. A dump stops on a view for which SHOW
// CREATE VIEW fails with error 1142, and, where it reads the references of the
// views from VIEW_DEFINITION, on an empty definition; both are results here.
func (s *Snapshot) viewFindings(ctx context.Context, views []string) ([]finding.Finding, error) {
	var out []finding.Finding
	denied := map[string]bool{}
	for _, v := range views {
		_, err := s.showCreate(ctx, "VIEW", v)
		var me *mysql.MySQLError
		if errors.As(err, &me) && me.Number == errTableAccessDenied {
			denied[v] = true
			out = append(out, finding.Finding{ID: "C04", Severity: finding.Error, Scope: finding.Table, Object: v,
				Message:   fmt.Sprintf("SHOW CREATE VIEW %s is denied (SHOW VIEW privilege): %s", sqlvalue.QuoteIdent(v), me.Message),
				Recommend: []string{"grant SHOW VIEW on the view"}})
		} else if err != nil {
			return nil, fmt.Errorf("view %s: %w", sqlvalue.QuoteIdent(v), err)
		}
	}
	if s.dialect.viewsByDefinition && len(views) > 0 {
		defs, err := readViewDefinitions(ctx, s.conn, s.name)
		if err != nil {
			return nil, err
		}
		for _, f := range viewDefinitionFindings(defs) {
			if !denied[f.Object] {
				out = append(out, f)
			}
		}
	}
	slices.SortFunc(out, func(a, b finding.Finding) int {
		switch {
		case a.Object < b.Object:
			return -1
		case a.Object > b.Object:
			return 1
		}
		return 0
	})
	return out, nil
}

// columnFindings is the check C05 for the columns of tables (base tables, sorted
// by name): every table with a column that SHOW CREATE TABLE defines and the
// catalog hides from the account.
func (s *Snapshot) columnFindings(ctx context.Context, tables []string) ([]finding.Finding, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	columns, err := s.queryColumns(ctx)
	if err != nil {
		return nil, err
	}
	var out []finding.Finding
	for _, t := range tables {
		create, err := s.showCreate(ctx, "TABLE", t)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t), err)
		}
		fs, err := columnVisibilityFindings(t, create, columns[t])
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t), err)
		}
		for i := range fs {
			fs[i].Recommend = []string{"grant SELECT on the columns of the table"}
		}
		out = append(out, fs...)
	}
	return out, nil
}

// triggerFindings is the check C05 for the TRIGGER privilege on the database,
// which the dump needs even where there is no trigger (the server lists only
// the triggers the account may see). A privilege that cannot be decided from
// SHOW GRANTS is unknown, not an error.
func (s *Snapshot) triggerFindings(ctx context.Context) ([]finding.Finding, error) {
	held, known, err := s.holdsPrivilege(ctx, "TRIGGER")
	if err != nil {
		return nil, err
	}
	f := finding.Finding{ID: "C05", Scope: finding.Database, Object: s.name}
	switch {
	case !known:
		f.Severity = finding.Unknown
		f.Message = fmt.Sprintf("could not tell from SHOW GRANTS whether the account holds the TRIGGER privilege on database %s", sqlvalue.QuoteIdent(s.name))
	case !held:
		f.Severity = finding.Error
		f.Message = fmt.Sprintf("the account may not list the triggers of database %s: it needs TRIGGER, granted on *.* or on the database;"+
			" without it the server leaves them out of its catalog, so they would be missing from the dump", sqlvalue.QuoteIdent(s.name))
		f.Recommend = []string{"grant TRIGGER on the database"}
	default:
		return nil, nil
	}
	return []finding.Finding{f}, nil
}

// checkSnapshot is what the checks of the catalog read through: the connection
// of the check, with db as the database, and version the SELECT VERSION() of the
// server. Nothing was opened or locked.
func checkSnapshot(conn *sql.Conn, d dialect, version, db string, lg *slog.Logger) *Snapshot {
	return &Snapshot{conn: conn, dialect: d, version: version, name: db, log: lg}
}
