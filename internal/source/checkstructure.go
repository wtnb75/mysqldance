package source

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mysqldance/internal/finding"
	"mysqldance/internal/naming"
)

// databaseTables is a database that check looks at, with its base tables sorted
// by name.
type databaseTables struct {
	name   string
	tables []string
}

// tableFileOf is how the message of a name collision names the data file of a
// table, as the dump does.
func tableFileOf(db, table string) string { return fmt.Sprintf("table %q of database %q", table, db) }

// caseNameFindings is the check C10 for a server whose lower_case_table_names is
// lctn. Where it is not 0, the server compares the names without regard to case,
// which is a note. Where it is 0, the names of the schema and data files that
// the dump would write for dbs (caseSafe is its --case-safe-names) are claimed
// in the order of the dump, and every collision is an error. It recommends
// --case-safe-names only where that is not given.
func caseNameFindings(lctn int, caseSafe bool, dbs []databaseTables) []finding.Finding {
	if lctn != 0 {
		return []finding.Finding{{ID: "C10", Severity: finding.Info, Scope: finding.Server,
			Message: fmt.Sprintf("lower_case_table_names is %d: the server compares the names of tables without regard to case"+
				" (1 stores them in lower case, 2 as they were given); a restore destination with another setting may not match their case", lctn)}}
	}
	var out []finding.Finding
	var recommend []string
	if !caseSafe {
		recommend = []string{"--case-safe-names"}
	}
	seen := map[string]string{}
	claim := func(scope finding.Scope, object, name, what string) {
		if err := naming.Claim(seen, name, what); err != nil {
			out = append(out, finding.Finding{ID: "C10", Severity: finding.Error, Scope: scope, Object: object,
				Message: err.Error(), Recommend: recommend})
		}
	}
	for _, db := range dbs {
		plan := naming.NewPlanWith(db.name, db.tables, naming.PlanOptions{CaseSafe: caseSafe})
		claim(finding.Database, db.name, plan.SchemaFile(), fmt.Sprintf("the schema of database %q", db.name))
		for _, t := range db.tables {
			claim(finding.Table, db.name+"."+t, plan.DataFile(t), tableFileOf(db.name, t))
		}
	}
	return out
}

// largeTableFindings is the check C13 for tables: every base table without a
// key the dump would order by whose row estimate is above threshold, with the
// message of the warning of the dump. The Object is the table name; the caller
// puts the database in front.
func largeTableFindings(tables []tableRow, columns map[string][]columnRow, keys map[string]map[string][]string, threshold int64) []finding.Finding {
	var out []finding.Finding
	for _, r := range tables {
		if r.typ != "BASE TABLE" || !largeUnkeyed(chooseKey(keys[r.name], columns[r.name]), r.rows, threshold) {
			continue
		}
		out = append(out, finding.Finding{ID: "C13", Severity: finding.Warn, Scope: finding.Table, Object: r.name,
			Message: largeTableMessage(r.name, r.rows)})
	}
	return out
}

// columnCharset is the CHARACTER_SET_NAME and COLLATION_NAME of a column, both
// empty for a column that has none.
type columnCharset struct{ charset, collation string }

// charsetFindings is the check C16 for the database db: the character sets and
// the collations of cols, each once and sorted by name. It only states them; it
// does not judge where they can be restored. There is no result for a database
// whose columns have none.
func charsetFindings(db string, cols []columnCharset) []finding.Finding {
	charsets, collations := map[string]bool{}, map[string]bool{}
	for _, c := range cols {
		if c.charset != "" {
			charsets[c.charset] = true
		}
		if c.collation != "" {
			collations[c.collation] = true
		}
	}
	if len(charsets) == 0 && len(collations) == 0 {
		return nil
	}
	list := func(m map[string]bool) string { return strings.Join(slices.Sorted(maps.Keys(m)), ", ") }
	return []finding.Finding{{ID: "C16", Severity: finding.Info, Scope: finding.Database, Object: db,
		Message: fmt.Sprintf("character sets of the columns: %s; collations: %s", list(charsets), list(collations))}}
}

// columnCharsets reads the character set and the collation of every column of
// tables (base tables of the current database). The columns of views are left
// out.
func (s *Snapshot) columnCharsets(ctx context.Context, tables []string) ([]columnCharset, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	rows, err := s.conn.QueryContext(ctx, s.dialect.defColumns, s.name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	base := map[string]bool{}
	for _, t := range tables {
		base[t] = true
	}
	var out []columnCharset
	for rows.Next() {
		var table string
		var charset, collation sql.NullString
		var skip sql.RawBytes
		// The columns of dialect.defColumns: the table, six that are not needed
		// here, then the character set and the collation.
		if err := rows.Scan(&table, &skip, &skip, &skip, &skip, &skip, &skip, &charset, &collation); err != nil {
			return nil, err
		}
		if base[table] {
			out = append(out, columnCharset{charset.String, collation.String})
		}
	}
	return out, rows.Err()
}

// structureFindings runs the checks C13 and C16 of one database, whose tables
// and views are list and whose base tables are tables.
func (s *Snapshot) structureFindings(ctx context.Context, list []tableRow, tables []string) ([]finding.Finding, error) {
	var out []finding.Finding
	if len(tables) > 0 {
		columns, err := s.queryColumns(ctx)
		if err != nil {
			return nil, err
		}
		keys, err := s.listUniqueKeys(ctx)
		if err != nil {
			return nil, err
		}
		out = s.qualify(largeTableFindings(list, columns, keys, s.largeTableRows))
	}
	cols, err := s.columnCharsets(ctx, tables)
	if err != nil {
		return nil, err
	}
	// The Object of C16 is the database itself, so it is not qualified.
	return append(out, charsetFindings(s.name, cols)...), nil
}
