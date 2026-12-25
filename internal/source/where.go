package source

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/sqlvalue"
)

const whereLabel = "where"

// ParseWhereSpec splits DB.TABLE=CONDITION at the first equals sign; the
// condition is what follows it, as given. Its errors never repeat the spec,
// because the condition is the user's text and may hold values.
func ParseWhereSpec(spec string) (db, table, cond string, err error) {
	target, cond, ok := strings.Cut(spec, "=")
	if !ok {
		return "", "", "", errors.New("not of the form DB.TABLE=CONDITION")
	}
	db, table, ok = strings.Cut(target, ".")
	if !ok || db == "" || table == "" {
		return "", "", "", errors.New("the part before = is not of the form DB.TABLE")
	}
	if strings.TrimSpace(cond) == "" {
		return "", "", "", fmt.Errorf("the condition of %q is empty", db+"."+table)
	}
	return db, table, cond, nil
}

// whereSpec is one --where after its form is checked.
type whereSpec struct{ db, table, cond string }

// whereSet is the conditions by database and then by table, the table spelled
// as the catalog spells it.
type whereSet map[string]map[string]string

// of returns the condition of table of db, or "".
func (w whereSet) of(db, table string) string {
	return w[db][table]
}

// checkWhereSpecs checks the form of every spec, that its database is one of
// dbs, that no table is given twice and that none is also excluded or dumped
// without data, spelled the same, without connecting. The errors name DB.TABLE
// only.
func checkWhereSpecs(specs, dbs []string, exclude, noData [][2]string) ([]whereSpec, error) {
	var out []whereSpec
	seen := map[[2]string]bool{}
	for _, spec := range specs {
		db, table, cond, err := ParseWhereSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", whereLabel, err)
		}
		name := db + "." + table
		if !slices.Contains(dbs, db) {
			return nil, fmt.Errorf("%s %q: database %q is not one of the databases to dump", whereLabel, name, db)
		}
		key := [2]string{db, table}
		if seen[key] {
			return nil, fmt.Errorf("%s %q: the table is given more than once", whereLabel, name)
		}
		seen[key] = true
		if slices.Contains(exclude, key) {
			return nil, whereConflict(name, excludeLabel)
		}
		if slices.Contains(noData, key) {
			return nil, whereConflict(name, noDataLabel)
		}
		out = append(out, whereSpec{db, table, cond})
	}
	return out, nil
}

func whereConflict(name, label string) error {
	return fmt.Errorf("%s %q: the table is also given to %s, which has no rows to filter", whereLabel, name, label)
}

// resolveWheres checks on the server that every spec names a base table of a
// database being dumped, and that the condition is valid for it, by running
// SELECT 1 FROM table WHERE (condition) LIMIT 0. It returns the conditions with
// each table spelled as the catalog has it, and fails when two specs, or a spec
// and an exclude or no-data table, turn out to be one table. Its errors name
// DB.TABLE and the number of the server's error, never the condition: the
// server's message may quote it.
func resolveWheres(ctx context.Context, sdb *sql.DB, specs []whereSpec, excluded, noData excludeSet, connectTimeout time.Duration) (whereSet, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	conn, err := connWithin(ctx, sdb, connectTimeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	set := whereSet{}
	checked := map[string]bool{}
	seen := map[[2]string]bool{}
	for _, sp := range specs {
		name, err := resolveBaseTable(ctx, conn, sp.db, sp.table, whereLabel, checked)
		if err != nil {
			return nil, err
		}
		schema, err := catalogSchema(ctx, conn, sp.db)
		if err != nil {
			return nil, err
		}
		spec := sp.db + "." + name
		key := [2]string{schema, name}
		switch {
		case seen[key]:
			return nil, fmt.Errorf("%s %q: the table is given more than once", whereLabel, spec)
		case excluded.has(sp.db, name):
			return nil, whereConflict(spec, excludeLabel)
		case noData.has(sp.db, name):
			return nil, whereConflict(spec, noDataLabel)
		}
		seen[key] = true
		if err := checkCondition(ctx, conn, sp.db, name, sp.cond); err != nil {
			return nil, err
		}
		if set[sp.db] == nil {
			set[sp.db] = map[string]string{}
		}
		set[sp.db][name] = sp.cond
	}
	return set, nil
}

// catalogSchema returns the name of the database as the catalog spells it, so
// that two spellings of one database (on a server that folds case) are found.
func catalogSchema(ctx context.Context, conn *sql.Conn, db string) (string, error) {
	var name string
	err := conn.QueryRowContext(ctx, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?", db).Scan(&name)
	return name, err
}

// checkCondition runs the condition against the table without reading a row.
func checkCondition(ctx context.Context, conn *sql.Conn, db, table, cond string) error {
	q := "SELECT 1 FROM " + sqlvalue.QuoteIdent(db) + "." + sqlvalue.QuoteIdent(table) + " WHERE (" + cond + ") LIMIT 0"
	rows, err := conn.QueryContext(ctx, q)
	if err == nil {
		err = rows.Err()
		_ = rows.Close()
	}
	if err == nil {
		return nil
	}
	if me, ok := errors.AsType[*mysql.MySQLError](err); ok {
		return fmt.Errorf("%s %q: the server rejected the condition (error %d)", whereLabel, db+"."+table, me.Number)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s %q: the condition could not be checked: %w", whereLabel, db+"."+table, err)
}

// whereOf returns the condition of the table of the current database, or "".
func (s *Snapshot) whereOf(table string) string {
	return s.where.of(s.name, table)
}
