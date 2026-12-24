package source

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"
)

// TableDef is the structure of a base table as the catalog reports it: what a
// writer for another DBMS needs to build its own table definition, where
// TableInfo.Create is MySQL text only.
type TableDef struct {
	// Columns lists all columns in ordinal order, generated ones included.
	Columns []ColumnDef
	// Indexes lists the indexes sorted by name, the primary key (named
	// PRIMARY) among them.
	Indexes []IndexDef
	// ForeignKeys lists the foreign keys sorted by name.
	ForeignKeys []ForeignKey
	// Checks lists the CHECK constraints sorted by name. A CHECK written on a
	// column is listed like one written on the table.
	Checks []CheckDef
	// Partitions lists how the table is partitioned: the partitioning, then the
	// subpartitioning when there is one. Empty for a table that is not
	// partitioned.
	Partitions []PartitionDef
}

// PartitionDef is the partitioning of a TableDef, or its subpartitioning when
// Sub is set. Method is PARTITION_METHOD (RANGE, LIST, HASH, KEY, RANGE COLUMNS,
// ...) and Expression is PARTITION_EXPRESSION, which for the COLUMNS methods and
// KEY is the list of columns. Only the masking rules read it (B-208).
type PartitionDef struct {
	Method     string
	Expression string
	Sub        bool
}

// CheckDef is one CHECK constraint of a TableDef.
type CheckDef struct {
	Name string
	// Clause is CHECK_CLAUSE: the expression in MySQL syntax. MySQL writes it
	// inside parentheses, MariaDB does not.
	Clause string
	// Enforced is false for a constraint declared NOT ENFORCED (MySQL 8.0.16+).
	Enforced bool
}

// ColumnDef is one column of a TableDef.
type ColumnDef struct {
	Name string
	// Type is COLUMN_TYPE (e.g. "int unsigned", "decimal(10,2)"); DataType is
	// DATA_TYPE (e.g. "int", "decimal").
	Type, DataType string
	// CharacterSet is CHARACTER_SET_NAME, empty for a column that has none.
	CharacterSet string
	// Collation is COLLATION_NAME, empty for a column that has none.
	Collation string
	Nullable  bool
	// Default is COLUMN_DEFAULT, or nil if the column has none. When
	// DefaultExpr is true it is the text of a default expression (or
	// CURRENT_TIMESTAMP), otherwise the default value itself, unquoted.
	Default       *string
	DefaultExpr   bool
	OnUpdate      bool // ON UPDATE CURRENT_TIMESTAMP
	AutoIncrement bool
	Generated     bool // VIRTUAL or STORED GENERATED
	// GenExpr is the generation expression of a Generated column. MaskCatalog
	// reads it (B-221); Defs leaves it empty.
	GenExpr string
	// JSON is set by Objects for a LONGTEXT column that MariaDB keeps JSON in (a
	// CHECK of json_valid of the column alone): the rules treat it as a JSON
	// column. Defs leaves it false.
	JSON bool
}

// IndexDef is one index of a TableDef.
type IndexDef struct {
	Name   string
	Unique bool
	// Kind is INDEX_TYPE: BTREE, HASH, FULLTEXT or SPATIAL.
	Kind  string
	Parts []IndexPart
}

// IndexPart is one key part of an IndexDef.
type IndexPart struct {
	// Column is empty for a functional key part.
	Column string
	// Expression is the text of a functional key part. MaskCatalog reads it
	// (B-221); Defs leaves it empty.
	Expression string
	Desc       bool
	// Prefix is true when only a prefix of the column is indexed. PrefixLen is
	// its length: characters for a string column, bytes for a binary one.
	Prefix    bool
	PrefixLen int
}

// ForeignKey is one foreign key of a TableDef.
type ForeignKey struct {
	Name                string
	Columns             []string
	RefSchema, RefTable string
	RefColumns          []string
	// OnUpdate and OnDelete are the referential actions: RESTRICT, NO ACTION,
	// CASCADE, SET NULL or SET DEFAULT.
	OnUpdate, OnDelete string
}

// Defs returns the structure of every base table of the current database,
// keyed by table name. It reads the catalog only; Tables and Rows do not
// depend on it.
func (s *Snapshot) Defs(ctx context.Context) (_ map[string]TableDef, err error) {
	defer func() { err = s.hint(err) }()
	list, err := s.listTables(ctx)
	if err != nil {
		return nil, err
	}
	// Pointers, so that the readers below append in place.
	defs := map[string]*TableDef{}
	for _, r := range list {
		if r.typ == "BASE TABLE" && !s.excludes(r.name) {
			defs[r.name] = &TableDef{}
		}
	}
	for _, read := range []func(context.Context, map[string]*TableDef) error{
		s.defColumns, s.defIndexes, s.defForeignKeys, s.defChecks, s.defPartitions,
	} {
		if err := read(ctx, defs); err != nil {
			return nil, err
		}
	}
	out := make(map[string]TableDef, len(defs))
	for name, d := range defs {
		// Byte order, whatever collation the catalog sorted by.
		slices.SortFunc(d.Indexes, func(a, b IndexDef) int { return cmp.Compare(a.Name, b.Name) })
		slices.SortFunc(d.ForeignKeys, func(a, b ForeignKey) int { return cmp.Compare(a.Name, b.Name) })
		slices.SortFunc(d.Checks, func(a, b CheckDef) int { return cmp.Compare(a.Name, b.Name) })
		out[name] = *d
	}
	return out, nil
}

func (s *Snapshot) defColumns(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, s.dialect.defColumns, s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, nullable, extra string
		var def, charset, collation sql.NullString
		var c ColumnDef
		if err := rows.Scan(&table, &c.Name, &c.DataType, &c.Type, &nullable, &def, &extra, &charset, &collation); err != nil {
			return err
		}
		c.CharacterSet = charset.String
		c.Collation = collation.String
		d, ok := defs[table]
		if !ok {
			continue
		}
		c.Nullable = nullable == "YES"
		c.Default, c.DefaultExpr = s.dialect.columnDefault(def, c.DataType, extra)
		lower := strings.ToLower(extra)
		c.OnUpdate = strings.Contains(lower, "on update")
		c.AutoIncrement = strings.Contains(lower, "auto_increment")
		c.Generated = strings.Contains(lower, "virtual generated") || strings.Contains(lower, "stored generated")
		d.Columns = append(d.Columns, c)
	}
	return rows.Err()
}

func (s *Snapshot) defIndexes(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, s.dialect.defIndexes, s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, name, kind string
		var nonUnique int
		var col, collation sql.NullString
		var sub sql.NullInt64
		if err := rows.Scan(&table, &name, &nonUnique, &kind, &col, &collation, &sub); err != nil {
			return err
		}
		d, ok := defs[table]
		if !ok {
			continue
		}
		part := IndexPart{Column: col.String, Desc: collation.String == "D", Prefix: sub.Valid, PrefixLen: int(sub.Int64)}
		if n := len(d.Indexes); n > 0 && d.Indexes[n-1].Name == name {
			d.Indexes[n-1].Parts = append(d.Indexes[n-1].Parts, part)
		} else {
			d.Indexes = append(d.Indexes, IndexDef{Name: name, Unique: nonUnique == 0, Kind: kind, Parts: []IndexPart{part}})
		}
	}
	return rows.Err()
}

func (s *Snapshot) defForeignKeys(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, s.dialect.defForeignKeys, s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, name, col, refSchema, refTable, refCol, onUpdate, onDelete string
		if err := rows.Scan(&table, &name, &col, &refSchema, &refTable, &refCol, &onUpdate, &onDelete); err != nil {
			return err
		}
		d, ok := defs[table]
		if !ok {
			continue
		}
		if n := len(d.ForeignKeys); n > 0 && d.ForeignKeys[n-1].Name == name {
			fk := &d.ForeignKeys[n-1]
			fk.Columns = append(fk.Columns, col)
			fk.RefColumns = append(fk.RefColumns, refCol)
		} else {
			d.ForeignKeys = append(d.ForeignKeys, ForeignKey{
				Name: name, Columns: []string{col}, RefSchema: refSchema, RefTable: refTable,
				RefColumns: []string{refCol}, OnUpdate: onUpdate, OnDelete: onDelete,
			})
		}
	}
	return rows.Err()
}

// unescapeCheckClause undoes the escaping that MySQL puts on CHECK_CLAUSE:
// the text of the expression comes back as if it were the body of a string, with
// \' for every quote and \\ for every backslash. A quote with no backslash before
// it means that the server did not escape (the quote that opens a literal is
// never preceded by one), so the text is returned as it is.
func unescapeCheckClause(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' && (i == 0 || s[i-1] != '\\') {
			return s
		}
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '\'') {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (s *Snapshot) defPartitions(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, s.dialect.defPartitions, s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table string
		var method, expr, subMethod, subExpr sql.NullString
		if err := rows.Scan(&table, &method, &expr, &subMethod, &subExpr); err != nil {
			return err
		}
		d, ok := defs[table]
		if !ok || len(d.Partitions) > 0 {
			continue
		}
		d.Partitions = append(d.Partitions, PartitionDef{Method: method.String, Expression: expr.String})
		if subMethod.Valid && subMethod.String != "" {
			d.Partitions = append(d.Partitions, PartitionDef{Method: subMethod.String, Expression: subExpr.String, Sub: true})
		}
	}
	return rows.Err()
}

func (s *Snapshot) defChecks(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, s.dialect.defChecks, s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, name, clause, enforced string
		if err := rows.Scan(&table, &name, &clause, &enforced); err != nil {
			return err
		}
		if s.dialect.escapedCheckClause {
			clause = unescapeCheckClause(clause)
		}
		if d, ok := defs[table]; ok {
			d.Checks = append(d.Checks, CheckDef{Name: name, Clause: clause, Enforced: enforced != "NO"})
		}
	}
	return rows.Err()
}
