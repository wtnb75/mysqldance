package source

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// The values of InspectOptions.Target: the DBMS the dump that check asks about
// writes for. They are the values of --target.
const (
	TargetMySQL       = "mysql"
	TargetSQLite      = "sqlite"
	TargetPostgres    = "postgres"
	TargetCockroachDB = "cockroachdb"
	TargetD1          = "d1"
)

// InspectOptions is what the checks of Inspect depend on besides the
// connection (design document, section 13.3).
type InspectOptions struct {
	// Target is the --target the dump would run with. Empty means TargetMySQL.
	// It decides the severity of C09: a value or a default that the target
	// cannot hold is an error (or a warning) for TargetPostgres and
	// TargetCockroachDB only. It also decides the severity of C17.
	Target string
	// ReplaceUnmappable is the --replace-unmappable of the dump: C17 is then a
	// warning, not an error, for the targets other than MySQL.
	ReplaceUnmappable bool
	// CaseSafeNames is the --case-safe-names of the dump: C10 then compares the
	// file names that escape the upper-case letters.
	CaseSafeNames bool
	// NoScan leaves out the checks that read the rows of the tables. The checks
	// of the structure (the catalog) are not left out.
	NoScan bool
	// Sent, when set, gets every statement that was sent; the tests use it to
	// see that check only reads.
	Sent func(query string)
	// atEnd, when set, gets the connection just before the ROLLBACK at the end.
	// Only the tests set it, to read the counters of the session (13.6).
	atEnd func(ctx context.Context, conn *sql.Conn)
}

func (o InspectOptions) postgres() bool {
	return o.Target == TargetPostgres || o.Target == TargetCockroachDB
}

// zeroDatePredicate is true for a value of the column col that the dump of
// --target postgres refuses as a date (sqlvalue.PostgresLiteral): a year before
// 1 (the zero date), a month of 0 or a day of 0. The session works with
// sql_mode = ” (13.2), where the comparison with a zero date is accepted.
func zeroDatePredicate(col string) string {
	return fmt.Sprintf("%[1]s < '0001-01-01' OR DAY(%[1]s) = 0 OR MONTH(%[1]s) = 0", col)
}

// zeroDateQuery is the query that counts, in one pass over the table, the values
// of each of cols that zeroDatePredicate holds for. A column with only NULL
// gives 0, not NULL.
func (s *Snapshot) zeroDateQuery(table string, cols []string) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = "COALESCE(SUM(" + zeroDatePredicate(sqlvalue.QuoteIdent(c)) + "), 0)"
	}
	return "SELECT " + strings.Join(parts, ", ") + " FROM " + s.qualified(table)
}

// isDateColumn tells whether a column of this DATA_TYPE is read as a date by the
// dump of --target postgres (a PGDate or a PGTimestamp column).
func isDateColumn(dataType string) bool {
	switch strings.ToLower(dataType) {
	case "date", "datetime", "timestamp":
		return true
	}
	return false
}

// zeroDateFindings is the check C09 for the values of the tables (base tables,
// sorted by name): one result for each column that holds a zero or partial date,
// with the number of them. It reads each table once. A column the dump does not
// write (a generated one) is left out.
func (s *Snapshot) zeroDateFindings(ctx context.Context, tables []string, opt InspectOptions) ([]finding.Finding, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	columns, err := s.queryColumns(ctx)
	if err != nil {
		return nil, err
	}
	var out []finding.Finding
	for _, t := range tables {
		var names []string
		for _, c := range columns[t] {
			if isDateColumn(c.dataType) && !c.generated {
				names = append(names, c.name)
			}
		}
		if len(names) == 0 {
			continue
		}
		counts, err := s.countRow(ctx, s.zeroDateQuery(t, names), len(names))
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", sqlvalue.QuoteIdent(t), err)
		}
		for i, n := range counts {
			if n > 0 {
				out = append(out, zeroDateFinding(t, names[i], n, opt))
			}
		}
	}
	return out, nil
}

// countRow runs a query that returns one row of n counts (the sums of
// zeroDateQuery or unassignedQuery) and returns them.
func (s *Snapshot) countRow(ctx context.Context, query string, n int) ([]int64, error) {
	counts := make([]sql.NullInt64, n)
	dest := make([]any, n)
	for i := range counts {
		dest[i] = &counts[i]
	}
	if err := s.conn.QueryRowContext(ctx, query).Scan(dest...); err != nil {
		return nil, err
	}
	out := make([]int64, n)
	for i, c := range counts {
		out[i] = c.Int64
	}
	return out, nil
}

// zeroDateFinding is the check C09 for the n values of column col of table that
// are a zero or partial date. Where the target is PostgreSQL the dump stops on
// the first of them; a restore of the other targets takes them through the
// SET SQL_MODE of the header (B-079). The Object is "table.column"; the caller
// puts the database in front.
func zeroDateFinding(table, col string, n int64, opt InspectOptions) finding.Finding {
	f := finding.Finding{ID: "C09", Scope: finding.Column, Object: table + "." + col}
	what := fmt.Sprintf("%d value(s) of column %s are a zero or partial date (a year of 0, or a month or a day of 0)", n, sqlvalue.QuoteIdent(col))
	if opt.postgres() {
		f.Severity = finding.Error
		f.Message = what + ", which is not a date PostgreSQL accepts: a dump with --target " + opt.Target + " stops on the first"
		f.Recommend = []string{"--target mysql", "--target sqlite"}
		return f
	}
	f.Severity = finding.Info
	f.Message = what + "; the restore takes them through the SET SQL_MODE of the header, but they are not a date PostgreSQL accepts"
	return f
}

// zeroDefaultFindings is the check C09 for the columns of the base tables whose
// DEFAULT is a zero date (read from COLUMN_DEFAULT, so it is of the structure,
// not of the rows). The dump of --target postgres leaves such a default out and
// warns.
func (s *Snapshot) zeroDefaultFindings(ctx context.Context, tables []string, opt InspectOptions) ([]finding.Finding, error) {
	isTable := make(map[string]bool, len(tables))
	for _, t := range tables {
		isTable[t] = true
	}
	rows, err := s.conn.QueryContext(ctx,
		"SELECT TABLE_NAME, COLUMN_NAME, COLUMN_DEFAULT FROM information_schema.COLUMNS"+
			" WHERE TABLE_SCHEMA = ? AND DATA_TYPE IN ('date', 'datetime', 'timestamp') AND COLUMN_DEFAULT IS NOT NULL"+
			" ORDER BY TABLE_NAME, ORDINAL_POSITION", s.name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []finding.Finding
	for rows.Next() {
		var table, col, def string
		if err := rows.Scan(&table, &col, &def); err != nil {
			return nil, err
		}
		// MariaDB shows the default as a literal, with quotes.
		if !isTable[table] || !strings.HasPrefix(strings.TrimPrefix(def, "'"), "0000-00-00") {
			continue
		}
		f := finding.Finding{ID: "C09", Scope: finding.Column, Object: table + "." + col}
		if opt.postgres() {
			f.Severity = finding.Warn
			f.Message = fmt.Sprintf("column %s has the DEFAULT %s, which is not a date PostgreSQL accepts: a dump with --target %s leaves the default out",
				sqlvalue.QuoteIdent(col), strings.Trim(def, "'"), opt.Target)
		} else {
			f.Severity = finding.Info
			f.Message = fmt.Sprintf("column %s has the DEFAULT %s, a zero date; the restore takes it through the SET SQL_MODE of the header",
				sqlvalue.QuoteIdent(col), strings.Trim(def, "'"))
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// zeroDateSettingFinding is the check C09 for the settings of the server that
// let a zero date be made: explicit_defaults_for_timestamp off and no
// NO_ZERO_DATE in the sql_mode (the default of MySQL 5.6). It returns false for
// a server that has no such variable (MySQL 5.5) or where one of them is not
// read.
func zeroDateSettingFinding(explicitDefaults, sqlMode string, ok bool) (finding.Finding, bool) {
	if !ok || (explicitDefaults != "OFF" && explicitDefaults != "0") ||
		strings.Contains(strings.ToUpper(sqlMode), "NO_ZERO_DATE") {
		return finding.Finding{}, false
	}
	return finding.Finding{ID: "C09", Severity: finding.Info, Scope: finding.Server,
		Message: "explicit_defaults_for_timestamp is OFF and the sql_mode has no NO_ZERO_DATE: a TIMESTAMP column without a DEFAULT gets" +
			" the DEFAULT '0000-00-00 00:00:00', which --target postgres and cockroachdb leave out with a warning"}, true
}

// zeroDateSettings reads the two variables of zeroDateSettingFinding from the
// server (the global values, not those of this session, which sql_mode = ”
// replaces). SHOW does not fail for a variable the server lacks; the variable is
// just not in the result.
func zeroDateSettings(ctx context.Context, conn *sql.Conn) (finding.Finding, bool, error) {
	rows, err := conn.QueryContext(ctx,
		"SHOW GLOBAL VARIABLES WHERE Variable_name IN ('explicit_defaults_for_timestamp', 'sql_mode')")
	if err != nil {
		return finding.Finding{}, false, err
	}
	defer func() { _ = rows.Close() }()
	vars := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return finding.Finding{}, false, err
		}
		vars[strings.ToLower(name)] = value
	}
	if err := rows.Err(); err != nil {
		return finding.Finding{}, false, err
	}
	explicit, hasExplicit := vars["explicit_defaults_for_timestamp"]
	mode, hasMode := vars["sql_mode"]
	f, found := zeroDateSettingFinding(strings.ToUpper(explicit), mode, hasExplicit && hasMode)
	return f, found, nil
}

// noScanFinding tells that the checks of the rows were left out, so that the
// absence of a result is not taken for "checked, nothing found".
func noScanFinding(opt InspectOptions) finding.Finding {
	left := "the zero dates in C09, the latin1 columns in C12, the codes without a character in C17"
	// C11 reads the rows with --target postgres or cockroachdb only.
	if opt.postgres() {
		left += ", the values --target cannot hold in C11"
	}
	return finding.Finding{ID: "C09", Severity: finding.Info, Scope: finding.Server,
		Message: "--no-scan: the checks that read the rows of the tables were not run (" + left + "); the checks of the structure were"}
}
