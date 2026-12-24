package source

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

// dialect collects everything that depends on the kind and version of the
// server: the catalog queries, the session settings, and how some of their
// results are read. Support for another server (MariaDB) or version (5.7, 5.6 and 5.5, which
// lack VIEW_TABLE_USAGE and INVISIBLE columns) is added here, in one place;
// no other code branches on the server.
//
// Each query takes the target schema name as its parameter(s) and returns
// the columns documented next to it.
type dialect struct {
	// name is the name of the dialect that mysqldance check reports (C01).
	name string
	// session lists the statements that pin the session settings changing
	// SHOW CREATE output or value text. They run before the snapshot starts.
	session []string
	// tolerate maps a statement of session to the MySQL error number that is
	// ignored when that statement fails with it (the server lacks the variable).
	// Any other error of the statement, and any error of a statement not listed,
	// fails the session.
	tolerate map[string]uint16
	// tables: TABLE_NAME, TABLE_TYPE, ENGINE, TABLE_ROWS. Param: schema.
	tables string
	// columns: TABLE_NAME, COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, IS_NULLABLE, EXTRA,
	// CHARACTER_SET_NAME (NULL for a column that has none), in
	// ordinal order. EXTRA contains "VIRTUAL GENERATED" / "STORED GENERATED"
	// for generated columns and "INVISIBLE" (8.0.23+) for invisible ones.
	// Param: schema.
	columns string
	// uniqueKeys: TABLE_NAME, INDEX_NAME, COLUMN_NAME (NULL for functional
	// key parts, 8.0.13+) for unique indexes, in SEQ_IN_INDEX order.
	// Param: schema.
	uniqueKeys string
	// viewDeps returns what each of views references: same, the objects of
	// schema, as (view, referenced name) pairs (names not in views may be
	// returned too; the caller keeps the views only), and foreign, the other
	// databases it reads, as (view, database name) pairs. The system schemas
	// (mysql, sys and so on) are not reported: every server has them.
	viewDeps func(ctx context.Context, conn *sql.Conn, schema string, views []string) (same, foreign []viewDep, err error)
	// viewsByDefinition is true when viewDeps is viewDefinitions, which fails
	// for a view whose definition is not visible (check C04 asks the same).
	viewsByDefinition bool
	// defColumns: TABLE_NAME, COLUMN_NAME, DATA_TYPE, COLUMN_TYPE,
	// IS_NULLABLE, COLUMN_DEFAULT, EXTRA, CHARACTER_SET_NAME, COLLATION_NAME
	// (both NULL for a column that has none) in ordinal order. Param: schema.
	defColumns string
	// columnDefault reads COLUMN_DEFAULT (with the DATA_TYPE and EXTRA of the
	// same column) as the default value, unquoted, or nil when the column has
	// none; expr reports that the text is a default expression, not a value.
	columnDefault func(raw sql.NullString, dataType, extra string) (def *string, expr bool)
	// defIndexes: TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE, COLUMN_NAME
	// (NULL for functional key parts), COLLATION ('D' for descending),
	// SUB_PART (set for prefix keys) in SEQ_IN_INDEX order. Param: schema.
	defIndexes string
	// defForeignKeys: TABLE_NAME, CONSTRAINT_NAME, COLUMN_NAME,
	// REFERENCED_TABLE_SCHEMA, REFERENCED_TABLE_NAME, REFERENCED_COLUMN_NAME,
	// UPDATE_RULE, DELETE_RULE, one row per column in key order. Param: schema.
	defForeignKeys string
	// defChecks: TABLE_NAME, CONSTRAINT_NAME, CHECK_CLAUSE and ENFORCED ('YES'
	// or 'NO') of CHECK constraints (8.0.16+, MariaDB 10.2+). Param: schema.
	defChecks string
	// defPartitions: TABLE_NAME, PARTITION_METHOD, PARTITION_EXPRESSION,
	// SUBPARTITION_METHOD and SUBPARTITION_EXPRESSION of each partition: a row per
	// partition, all with the same values for one table, so the reader keeps the
	// first. There is no DISTINCT or ORDER BY: MariaDB fails them with "Out of
	// sort memory" on the wide columns of this table. Param: schema.
	defPartitions string
	// escapedCheckClause: CHECK_CLAUSE comes back escaped once more (MySQL 8.0
	// and 8.4: \' for a quote, \\ for a backslash), see unescapeCheckClause.
	escapedCheckClause bool
	// jsonCheckAlias is set for a server that has no JSON type: it spells JSON as
	// LONGTEXT with a CHECK (json_valid(column)) (MariaDB), see jsoncolumn.go.
	jsonCheckAlias bool
	// noGlobalLock is set for a server that rejects FLUSH TABLES WITH READ LOCK
	// (TiDB). It is never taken: a dump reads inside START TRANSACTION WITH
	// CONSISTENT SNAPSHOT only, and --jobs above 1 is refused (see
	// checkParallelSupported).
	noGlobalLock bool
}

// errUnknownSystemVariable is MySQL error 1193 (ER_UNKNOWN_SYSTEM_VARIABLE).
const errUnknownSystemVariable = 1193

// tolerated reports whether err, the failure of stmt, is one that the dialect
// ignores (see dialect.tolerate).
func (d dialect) tolerated(stmt string, err error) bool {
	want, ok := d.tolerate[stmt]
	var me *mysql.MySQLError
	return ok && errors.As(err, &me) && me.Number == want
}

// viewDep says that a view references an object of the same schema, or (for
// the foreign result of viewDeps) a schema.
type viewDep struct{ view, ref string }

// systemSchemas are the schemas every server has. A view that reads one of
// them restores anywhere, so it is not a reference to another database.
var systemSchemas = map[string]bool{"information_schema": true, "mysql": true, "performance_schema": true, "sys": true}

// Session settings both servers have.
var (
	// max_sort_length is raised to its maximum (8 MiB) so ORDER BY on a string key
	// compares every byte of it whatever the server default (1024) is. No
	// ascending order was seen to break at 1024 (MariaDB 10.11), only a
	// descending one, which dump does not use (B-144): this is a precaution.
	sessionPrelude = []string{
		"SET SESSION sql_mode = ''", "SET SESSION sql_quote_show_create = 1",
		"SET SESSION max_sort_length = 8388608",
	}
	sessionPostlude = []string{
		"SET time_zone = '+00:00'",
		"SET NAMES utf8mb4",
		"SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ",
	}
	// The servers without show_create_table_verbosity (MariaDB).
	sessionNoVerbosity = slices.Concat(sessionPrelude, sessionPostlude)
	// The servers with it (MySQL 8.x and 5.7; the latter also runs on servers
	// that lack it, see mysql57).
	sessionVerbosity = slices.Concat(sessionPrelude, []string{setVerbosity}, sessionPostlude)
)

const setVerbosity = "SET SESSION show_create_table_verbosity = 0"

var mysql8 = dialect{
	name:    "mysql8",
	session: sessionVerbosity,
	tables: "SELECT TABLE_NAME, TABLE_TYPE, ENGINE, TABLE_ROWS" +
		" FROM information_schema.TABLES WHERE TABLE_SCHEMA = ?",
	columns: "SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, IS_NULLABLE, EXTRA, CHARACTER_SET_NAME" +
		" FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ?" +
		" ORDER BY TABLE_NAME, ORDINAL_POSITION",
	uniqueKeys: "SELECT TABLE_NAME, INDEX_NAME, COLUMN_NAME" +
		" FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND NON_UNIQUE = 0" +
		" ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX",
	viewDeps: viewTableUsage,
	defColumns: "SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, EXTRA, CHARACTER_SET_NAME, COLLATION_NAME" +
		" FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ?" +
		" ORDER BY TABLE_NAME, ORDINAL_POSITION",
	columnDefault: mysqlColumnDefault,
	defIndexes: "SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE, COLUMN_NAME, COLLATION, SUB_PART" +
		" FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ?" +
		" ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX",
	defForeignKeys: "SELECT k.TABLE_NAME, k.CONSTRAINT_NAME, k.COLUMN_NAME," +
		" k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME," +
		" r.UPDATE_RULE, r.DELETE_RULE" +
		" FROM information_schema.KEY_COLUMN_USAGE k" +
		" JOIN information_schema.REFERENTIAL_CONSTRAINTS r" +
		" ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.TABLE_NAME = k.TABLE_NAME" +
		" AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME" +
		" WHERE k.TABLE_SCHEMA = ? AND k.REFERENCED_TABLE_NAME IS NOT NULL" +
		" ORDER BY k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION",
	// CHECK_CONSTRAINTS has no TABLE_NAME in MySQL, so the table comes from
	// TABLE_CONSTRAINTS, which also has ENFORCED.
	defChecks: "SELECT t.TABLE_NAME, t.CONSTRAINT_NAME, c.CHECK_CLAUSE, t.ENFORCED" +
		" FROM information_schema.TABLE_CONSTRAINTS t" +
		" JOIN information_schema.CHECK_CONSTRAINTS c" +
		" ON c.CONSTRAINT_SCHEMA = t.CONSTRAINT_SCHEMA AND c.CONSTRAINT_NAME = t.CONSTRAINT_NAME" +
		" WHERE t.CONSTRAINT_SCHEMA = ? AND t.CONSTRAINT_TYPE = 'CHECK'",
	escapedCheckClause: true,
	defPartitions: "SELECT TABLE_NAME, PARTITION_METHOD, PARTITION_EXPRESSION, SUBPARTITION_METHOD, SUBPARTITION_EXPRESSION" +
		" FROM information_schema.PARTITIONS WHERE TABLE_SCHEMA = ? AND PARTITION_METHOD IS NOT NULL",
}

// mariadb is MariaDB (checked on 10.11 and 11.4). Every catalog query of
// mysql8 works unchanged and returns the same columns; what differs is the
// session variables, the lack of VIEW_TABLE_USAGE, and the meaning of
// COLUMN_DEFAULT. SHOW CREATE output keeps MariaDB's own form (see the design
// document): a dump of MariaDB is for restoring into MariaDB.
var mariadb = func() dialect {
	d := mysql8
	d.name = "mariadb"
	d.session = sessionNoVerbosity
	d.viewDeps = viewDefinitions
	d.viewsByDefinition = true
	d.columnDefault = mariadbColumnDefault
	// MariaDB has the table name in CHECK_CONSTRAINTS and no ENFORCED: every
	// CHECK is enforced.
	d.defChecks = "SELECT TABLE_NAME, CONSTRAINT_NAME, CHECK_CLAUSE, 'YES'" +
		" FROM information_schema.CHECK_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ?"
	d.escapedCheckClause = false
	d.jsonCheckAlias = true
	return d
}()

// mysql57 is MySQL 5.7 (checked on 5.7.44), MySQL 5.6 (checked on 5.6.51) and
// MySQL 5.5.3 and later of 5.5 (checked on 5.5.62); the queries and their
// results are the same on 5.6.51 and 5.5.62. The catalog queries of mysql8
// work unchanged; what differs is the lack of VIEW_TABLE_USAGE, of
// show_create_table_verbosity before 5.7.22, and of DEFAULT_GENERATED in EXTRA.
// SHOW CREATE output keeps its 5.7 form (int(11), latin1): a dump of 5.7 is
// for restoring into 5.7 or 8.x as it is.
var mysql57 = func() dialect {
	d := mysql8
	d.name = "mysql57"
	// 5.7.22 and later have show_create_table_verbosity, and a global ON would
	// add ROW_FORMAT to SHOW CREATE TABLE. 5.7.21 and earlier, 5.6 and 5.5 lack it:
	// the version is not told apart, the statement is sent and only the error
	// "Unknown system variable" is ignored (B-141, R-069 in
	// docs/review-decisions.md).
	d.session = sessionVerbosity
	d.tolerate = map[string]uint16{setVerbosity: errUnknownSystemVariable}
	d.viewDeps = viewDefinitions
	d.viewsByDefinition = true
	d.columnDefault = mysql57ColumnDefault
	// 5.7, 5.6 and 5.5 parse a CHECK and ignore it: TABLE_CONSTRAINTS never lists one,
	// and it has neither CHECK_CONSTRAINTS nor ENFORCED, so the query keeps the
	// shape of the others and returns no row.
	d.defChecks = "SELECT TABLE_NAME, CONSTRAINT_NAME, '', 'YES' FROM information_schema.TABLE_CONSTRAINTS" +
		" WHERE CONSTRAINT_SCHEMA = ? AND CONSTRAINT_TYPE = 'CHECK'"
	d.escapedCheckClause = false
	return d
}()

// tidb is TiDB (checked on v8.5.7, which reports 8.0.11-TiDB-v8.5.7). Its
// catalog queries work as mysql8's do; what differs is the lack of
// show_create_table_verbosity (error 1193), the view references (read from
// VIEW_DEFINITION as for 5.7 and MariaDB, the choice of design doc section 11,
// B-070; VIEW_TABLE_USAGE was not tried), DEFAULT_GENERATED in EXTRA (defaults
// are read as 5.7 does), the COLUMN_NAME of an expression key part in STATISTICS
// (defIndexes below), and FLUSH TABLES WITH READ LOCK. SHOW CREATE output keeps TiDB's own form (/*T![clustered_index]
// CLUSTERED */, utf8mb4_bin): a dump of TiDB is for restoring into MySQL 8.x.
// TiDB drops CHECK, descending keys and INVISIBLE columns before this tool sees
// them, so nothing can be output for them.
var tidb = func() dialect {
	d := mysql8
	d.name = "tidb"
	d.session = sessionNoVerbosity
	d.viewDeps = viewDefinitions
	d.viewsByDefinition = true
	d.columnDefault = mysql57ColumnDefault
	d.noGlobalLock = true
	// TiDB writes the string "NULL", not a NULL, as the COLUMN_NAME of an
	// expression key part, and a column may be named NULL: EXPRESSION tells the
	// two apart (v8.5.7 checked, B-221).
	d.defIndexes = "SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE, IF(EXPRESSION IS NULL, COLUMN_NAME, NULL), COLLATION, SUB_PART" +
		" FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ?" +
		" ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX"
	// TiDB parses a CHECK and drops it unless tidb_enable_check_constraint is ON
	// (OFF by default). Even then TABLE_CONSTRAINTS lists no CHECK and has no
	// ENFORCED, and CHECK_CONSTRAINTS has no table name, so, as for 5.7, the query
	// keeps the shape of the others and returns no row. The condition 1 = 0 makes
	// that certain: a row would come with an empty clause (v8.5.7 checked, B-149).
	d.defChecks = "SELECT TABLE_NAME, CONSTRAINT_NAME, '', 'YES' FROM information_schema.TABLE_CONSTRAINTS" +
		" WHERE CONSTRAINT_SCHEMA = ? AND CONSTRAINT_TYPE = 'CHECK' AND 1 = 0"
	d.escapedCheckClause = false
	return d
}()

// checkParallelSupported refuses jobs above 1 for a server without FLUSH TABLES
// WITH READ LOCK: the connections could not start their snapshots at one point
// in time (design doc, section 6.1).
func checkParallelSupported(d dialect, jobs int) error {
	if jobs > 1 && d.noGlobalLock {
		return fmt.Errorf("--jobs %d is not supported on TiDB: the connections need FLUSH TABLES WITH READ LOCK to start their "+
			"snapshots at one point in time, and TiDB rejects it; reading at one time with @@tidb_snapshot is not "+
			"supported yet. Run with --jobs 1", jobs)
	}
	return nil
}

// dialectFor picks the dialect for a server reporting SELECT VERSION().
// MySQL 5.5.3 and later of 5.5 (5.5.62 was checked), MySQL 5.6 (5.6.51 was
// checked), MySQL 5.7 (5.7.44 was checked), MySQL 8.0 and later, MariaDB (10.11 and 11.4 were checked) and TiDB (v8.5.7 was checked) are
// supported; MariaDB and TiDB are not rejected by version.
func dialectFor(version string) (dialect, error) {
	lower := strings.ToLower(version)
	if strings.Contains(lower, "mariadb") {
		return mariadb, nil
	}
	// "8.0.11-TiDB-v8.5.7" reads as MySQL 8.0, so this comes before the major version.
	if strings.Contains(lower, "tidb") {
		return tidb, nil
	}
	// "8.0.46-0ubuntu0.22.04.1" and "5.7.44-log" read as 8 and 5.7.
	var major, minor, patch int
	n, _ := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch)
	switch {
	case n >= 1 && major >= 8:
		return mysql8, nil
	// 5.6 and 5.5 read as 5.7 does (the design document, section 11, B-079 and
	// B-080).
	case n >= 2 && major == 5 && (minor == 6 || minor == 7):
		return mysql57, nil
	// 5.5.3 is the first with utf8mb4. A 5.5 without a patch number is refused.
	case n == 3 && major == 5 && minor == 5 && patch >= 3:
		return mysql57, nil
	}
	return dialect{}, fmt.Errorf("unsupported server version %q: MySQL 5.5.3 or later (or MariaDB) is required", version)
}

// viewTableUsage reads the references of views from VIEW_TABLE_USAGE (8.0.13+).
func viewTableUsage(ctx context.Context, conn *sql.Conn, schema string, _ []string) (same, foreign []viewDep, err error) {
	// The server decides whether TABLE_SCHEMA is schema, so its rules for the
	// case of names apply.
	rows, err := conn.QueryContext(ctx, "SELECT VIEW_NAME, TABLE_SCHEMA, TABLE_NAME, TABLE_SCHEMA = ?"+
		" FROM information_schema.VIEW_TABLE_USAGE WHERE VIEW_SCHEMA = ?", schema, schema)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var view, refSchema, ref string
		var own bool
		if err := rows.Scan(&view, &refSchema, &ref, &own); err != nil {
			return nil, nil, err
		}
		switch {
		case own:
			same = append(same, viewDep{view, ref})
		case !systemSchemas[strings.ToLower(refSchema)]:
			foreign = append(foreign, viewDep{view, refSchema})
		}
	}
	return same, foreign, rows.Err()
}

// viewDefinitions finds the references of views in VIEW_DEFINITION, for a
// server without VIEW_TABLE_USAGE. A server shows the definition with every
// table and view qualified by its schema, so a reference is `schema`.`name`.
func viewDefinitions(ctx context.Context, conn *sql.Conn, schema string, views []string) (same, foreign []viewDep, err error) {
	defs, err := readViewDefinitions(ctx, conn, schema)
	if err != nil {
		return nil, nil, err
	}
	// An account without SHOW VIEW sees an empty definition. Reading it as
	// "no references" would silently order the views wrongly.
	if err := finding.FirstError(viewDefinitionFindings(defs)); err != nil {
		return nil, nil, err
	}
	// The databases to look for in the definitions. A schema without views has
	// nothing to look in.
	var schemas []string
	if len(views) > 0 {
		if schemas, err = schemaNames(ctx, conn); err != nil {
			return nil, nil, err
		}
	}
	return viewRefs(defs, schema, views), viewForeignRefs(defs, schema, views, schemas), nil
}

// readViewDefinitions reads VIEW_DEFINITION of every view of schema, by view
// name. The definition is empty for an account without SHOW VIEW.
func readViewDefinitions(ctx context.Context, conn *sql.Conn, schema string) (map[string]string, error) {
	rows, err := conn.QueryContext(ctx,
		"SELECT TABLE_NAME, VIEW_DEFINITION FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?", schema)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	defs := map[string]string{}
	for rows.Next() {
		var name string
		var def sql.NullString
		if err := rows.Scan(&name, &def); err != nil {
			return nil, err
		}
		defs[name] = def.String
	}
	return defs, rows.Err()
}

// viewDefinitionFindings is the check C04: a finding for every view of defs
// (name -> VIEW_DEFINITION) whose definition is empty, sorted by view name.
func viewDefinitionFindings(defs map[string]string) []finding.Finding {
	var out []finding.Finding
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		if defs[name] != "" {
			continue
		}
		out = append(out, finding.Finding{ID: "C04", Severity: finding.Error, Scope: finding.Table, Object: name,
			Message:   fmt.Sprintf("the definition of view %s is not visible (SHOW VIEW privilege)", sqlvalue.QuoteIdent(name)),
			Recommend: []string{"grant SHOW VIEW on the view"}})
	}
	return out
}

// schemaNames returns the names of all databases of the server.
func schemaNames(ctx context.Context, conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(ctx, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// viewForeignRefs returns which databases of schemas (the names of all the
// databases of the server) each definition in defs (view name ->
// VIEW_DEFINITION) reads, as (view, database) pairs in the order of views and
// then of the database names. A definition names every table with its
// database, so a database is read when `database`. appears in it. The schema
// itself and the system schemas do not count. Like viewRefs, this is a text
// search: a name inside a string literal counts, and so does a table alias that
// is also the name of a database. Both only add a warning, as does the case
// folding (for lower_case_table_names=2) when two databases differ only in case
// (R-149 in docs/review-decisions.md).
func viewForeignRefs(defs map[string]string, schema string, views, schemas []string) []viewDep {
	// The search text of each database that can count, in name order.
	type target struct{ db, prefix string }
	var targets []target
	for _, db := range slices.Sorted(slices.Values(schemas)) {
		lower := strings.ToLower(db)
		if lower != strings.ToLower(schema) && !systemSchemas[lower] {
			targets = append(targets, target{db, strings.ToLower(sqlvalue.QuoteIdent(db)) + ".`"})
		}
	}
	var out []viewDep
	for _, v := range views {
		def := strings.ToLower(defs[v])
		for _, t := range targets {
			if strings.Contains(def, t.prefix) {
				out = append(out, viewDep{v, t.db})
			}
		}
	}
	return out
}

// viewRefs returns which of views each definition in defs (view name ->
// VIEW_DEFINITION) references, in the order of views. A view
// does not reference itself. Names compare without regard to case (a server
// with lower_case_table_names=2 may spell them differently from TABLE_NAME),
// and a name inside a string literal would count too: both only add an
// ordering constraint, and a cycle they might form is not an error.
func viewRefs(defs map[string]string, schema string, views []string) []viewDep {
	var out []viewDep
	for _, v := range views {
		def := strings.ToLower(defs[v])
		for _, ref := range views {
			if ref != v && strings.Contains(def, strings.ToLower(sqlvalue.QuoteIdent(schema)+"."+sqlvalue.QuoteIdent(ref))) {
				out = append(out, viewDep{v, ref})
			}
		}
	}
	return out
}

// mysqlColumnDefault: COLUMN_DEFAULT is the value itself, unquoted, or NULL;
// an expression default is flagged by DEFAULT_GENERATED in EXTRA.
func mysqlColumnDefault(raw sql.NullString, _, extra string) (*string, bool) {
	if !raw.Valid {
		return nil, false
	}
	return &raw.String, strings.Contains(strings.ToLower(extra), "default_generated")
}

// mysql57ColumnDefault: as mysqlColumnDefault, but EXTRA has no
// DEFAULT_GENERATED. The only default expression 5.7 has is
// CURRENT_TIMESTAMP[(n)] of a TIMESTAMP or DATETIME column; the same text in a
// string column is a string.
func mysql57ColumnDefault(raw sql.NullString, dataType, _ string) (*string, bool) {
	if !raw.Valid {
		return nil, false
	}
	switch strings.ToLower(dataType) {
	case "timestamp", "datetime":
		return &raw.String, strings.HasPrefix(strings.ToUpper(raw.String), "CURRENT_TIMESTAMP")
	}
	return &raw.String, false
}

var numericLiteral = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]+)?$`)

// mariadbColumnDefault: COLUMN_DEFAULT is the text of the DEFAULT clause. SQL
// NULL means no default, the text NULL is DEFAULT NULL (a default of the
// string NULL is 'NULL', quoted), a quoted string is an escaped literal, a
// number or a bit string b'...' is a value, and anything else is an
// expression (current_timestamp(), uuid(), (`a` + 1)). EXTRA says nothing
// about it.
func mariadbColumnDefault(raw sql.NullString, _, _ string) (*string, bool) {
	if !raw.Valid || raw.String == "NULL" {
		return nil, false
	}
	s := raw.String
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		v := unquoteString(s[1 : len(s)-1])
		return &v, false
	}
	if numericLiteral.MatchString(s) || (strings.HasPrefix(s, "b'") && strings.HasSuffix(s, "'")) {
		return &s, false
	}
	return &s, true
}

// unquoteString undoes the escaping of a quoted string literal: a doubled
// quote and the backslash escapes of MySQL (\0 \b \n \r \t \Z, and \x for any
// other x). The \% and \_ escapes keep their backslash, as they do in a
// pattern.
func unquoteString(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'' && i+1 < len(s) && s[i+1] == '\'':
			b.WriteByte('\'')
			i++
		case c == '\\' && i+1 < len(s):
			i++
			switch s[i] {
			case '0':
				b.WriteByte(0)
			case 'b':
				b.WriteByte('\b')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'Z':
				b.WriteByte(0x1a)
			case '%', '_':
				b.WriteByte('\\')
				b.WriteByte(s[i])
			default:
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
