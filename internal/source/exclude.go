package source

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"mysqldance/internal/sqlvalue"
)

// SplitTableSpec splits a table given as DB.TABLE at the first dot. The name of
// a database that contains a dot cannot be written this way. Both parts must be
// non-empty.
func SplitTableSpec(spec string) (db, table string, err error) {
	db, table, ok := strings.Cut(spec, ".")
	if !ok || db == "" || table == "" {
		return "", "", fmt.Errorf("%q is not of the form DB.TABLE", spec)
	}
	return db, table, nil
}

// excludeSet is the tables left out of the dump, by database and then by table,
// spelled as the server's catalog spells them. Names are compared exactly.
type excludeSet map[string]map[string]bool

// has reports whether table of db is left out.
func (e excludeSet) has(db, table string) bool {
	return e[db][table]
}

// The names of the two lists of tables, as the errors about a spec say them.
const (
	excludeLabel = "exclude table"
	noDataLabel  = "no-data table"
)

// checkExcludeSpecs checks the form of every spec and that its database is one
// of dbs, without connecting. It returns the specs split into (db, table). label
// says which list the specs are from, for the errors.
func checkExcludeSpecs(specs, dbs []string, label string) ([][2]string, error) {
	var out [][2]string
	for _, spec := range specs {
		db, table, err := SplitTableSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		if !slices.Contains(dbs, db) {
			return nil, fmt.Errorf("%s %q: database %q is not one of the databases to dump", label, spec, db)
		}
		out = append(out, [2]string{db, table})
	}
	return out, nil
}

// checkNoOverlap fails when a table is in both lists, spelled the same, before
// any connection is made.
func checkNoOverlap(exclude, noData [][2]string) error {
	for _, sp := range noData {
		if slices.Contains(exclude, sp) {
			return overlapError(sp[0], sp[1])
		}
	}
	return nil
}

// checkNoOverlapResolved is checkNoOverlap for the names as the catalog spells
// them, which finds a table given in both lists with the case written differently.
func checkNoOverlapResolved(exclude, noData excludeSet) error {
	// Sorted, so the table the error names does not depend on the map order.
	for _, db := range slices.Sorted(maps.Keys(noData)) {
		for _, table := range slices.Sorted(maps.Keys(noData[db])) {
			if exclude.has(db, table) {
				return overlapError(db, table)
			}
		}
	}
	return nil
}

func overlapError(db, table string) error {
	return fmt.Errorf("table %q is given to both %s and %s (--exclude-table and --no-data-table); give it to one of them",
		db+"."+table, excludeLabel, noDataLabel)
}

// resolveExcludes checks on the server that every spec names a base table of
// a database being dumped, and returns the set with each name spelled as the
// catalog has it, so the later comparison follows the server's rules for the
// case of names (the same comparison as the catalog queries). A table that does
// not exist and a view are errors: a mistyped name must not pass silently.
// label says which list the specs are from, for the errors.
func resolveExcludes(ctx context.Context, sdb *sql.DB, specs [][2]string, label string, connectTimeout time.Duration) (excludeSet, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	conn, err := connWithin(ctx, sdb, connectTimeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	set := excludeSet{}
	checked := map[string]bool{}
	for _, sp := range specs {
		name, err := resolveBaseTable(ctx, conn, sp[0], sp[1], label, checked)
		if err != nil {
			return nil, err
		}
		if set[sp[0]] == nil {
			set[sp[0]] = map[string]bool{}
		}
		set[sp[0]][name] = true
	}
	return set, nil
}

// resolveBaseTable checks that db exists (once, recorded in checked) and that
// table is a base table of it, and returns its name as the catalog spells it.
func resolveBaseTable(ctx context.Context, conn *sql.Conn, db, table, label string, checked map[string]bool) (string, error) {
	spec := db + "." + table
	if !checked[db] {
		if err := checkDatabase(ctx, conn, db); err != nil {
			return "", err
		}
		checked[db] = true
	}
	var name, typ string
	err := conn.QueryRowContext(ctx,
		"SELECT TABLE_NAME, TABLE_TYPE FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?",
		db, table).Scan(&name, &typ)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("%s %q: no such table in database %q", label, spec, db)
	case err != nil:
		return "", err
	case typ != "BASE TABLE":
		return "", fmt.Errorf("%s %q: it is a %s, not a base table", label, spec, strings.ToLower(typ))
	}
	return name, nil
}

// excludes reports whether the table of the current database is left out.
func (s *Snapshot) excludes(table string) bool {
	return s.excluded.has(s.name, table)
}

// withoutData reports whether the table of the current database is dumped
// without its rows.
func (s *Snapshot) withoutData(table string) bool {
	return s.noData.has(s.name, table)
}

// ExcludedRefs returns a warning for each view of the current database that
// reads a table left out of the dump and, when keepsForeignKeys, for each foreign
// key of a table that is dumped that references one. The warnings say that the
// output still refers to the table, so a restore may fail unless it exists. An
// output that leaves such a foreign key out passes false: its writer reports the
// key. A view is found by the server's own list of what it reads (MySQL 8.0.13+)
// or else by a text search of its definition, and a view of another database that
// reads a left-out table is not found.
func (s *Snapshot) ExcludedRefs(ctx context.Context, keepsForeignKeys bool) (_ []Warning, err error) {
	defer func() { err = s.hint(err) }()
	if len(s.excluded) == 0 {
		return nil, nil
	}
	list, err := s.listTables(ctx)
	if err != nil {
		return nil, err
	}
	var warnings []Warning
	var views []string
	for _, r := range list {
		if r.typ == "VIEW" {
			views = append(views, r.name)
		}
	}
	if own := s.excluded[s.name]; len(views) > 0 && len(own) > 0 {
		// The text search looks for the names it is given, so the left-out tables
		// are given with the views; the other lookup ignores the list.
		names := slices.Concat(views, slices.Sorted(maps.Keys(own)))
		found, _, err := s.dialect.viewDeps(ctx, s.conn, s.name, names)
		if err != nil {
			return nil, err
		}
		isView := map[string]bool{}
		for _, v := range views {
			isView[v] = true
		}
		for _, d := range found {
			if isView[d.view] && own[d.ref] {
				// A view is not a table, so the warning has no Table.
				warnings = append(warnings, Warning{Message: fmt.Sprintf(
					"view %s reads table %s, which is excluded; the output still refers to it, so restoring it may fail unless the table exists",
					sqlvalue.QuoteIdent(d.view), sqlvalue.QuoteIdent(d.ref))})
			}
		}
	}
	if keepsForeignKeys {
		fks, err := s.excludedForeignKeys(ctx)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, fks...)
	}
	// Sorted by message, as the strings were before Warning, so the order is kept;
	// the table makes the order total.
	slices.SortFunc(warnings, func(a, b Warning) int {
		return cmp.Or(strings.Compare(a.Message, b.Message), strings.Compare(a.Table, b.Table))
	})
	return slices.Compact(warnings), nil
}

// excludedForeignKeys warns about each foreign key, in a table of the current
// database that is dumped, that references a table left out of the dump.
func (s *Snapshot) excludedForeignKeys(ctx context.Context) ([]Warning, error) {
	rows, err := s.conn.QueryContext(ctx, s.dialect.defForeignKeys, s.name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Warning
	for rows.Next() {
		var table, name, col, refSchema, refTable, refCol, onUpdate, onDelete string
		if err := rows.Scan(&table, &name, &col, &refSchema, &refTable, &refCol, &onUpdate, &onDelete); err != nil {
			return nil, err
		}
		if s.excludes(table) || !s.excludedAnyCase(refSchema, refTable) {
			continue
		}
		out = append(out, Warning{Table: table, Message: fmt.Sprintf(
			"foreign key %s of table %s references table %s.%s, which is excluded; the output still refers to it, so restoring it may fail unless the table exists",
			sqlvalue.QuoteIdent(name), sqlvalue.QuoteIdent(table), sqlvalue.QuoteIdent(refSchema), sqlvalue.QuoteIdent(refTable))})
	}
	return out, rows.Err()
}

// excludedAnyCase is excludes for a table of any database, with the database
// compared without regard to case: the catalog may spell the schema of a
// reference differently (lower_case_table_names=2).
func (s *Snapshot) excludedAnyCase(db, table string) bool {
	for d, tables := range s.excluded {
		if !strings.EqualFold(d, db) {
			continue
		}
		for t := range tables {
			// Only a warning hangs on this, so a false match on a server that
			// tells two tables apart by case costs nothing.
			if strings.EqualFold(t, table) {
				return true
			}
		}
	}
	return false
}
