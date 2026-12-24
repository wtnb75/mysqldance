package source

import (
	"context"
	"fmt"
	"strings"

	"mysqldance/internal/mask"
)

// MaskCatalog reads the catalog of every database in dbs, which the masking
// rules are checked against. It reads the catalog only. The connection is left
// on the first database, where Open leaves it.
func (s *Snapshot) MaskCatalog(ctx context.Context, dbs []string) (_ mask.Catalog, err error) {
	defer func() { err = s.hint(err) }()
	fold, err := s.FoldsTableCase(ctx)
	if err != nil {
		return mask.Catalog{}, err
	}
	cat := mask.Catalog{FoldTableCase: fold, Databases: map[string][]mask.CatalogTable{}}
	for i, db := range dbs {
		// Open leaves the first database selected.
		if i > 0 {
			if err := s.Use(ctx, db); err != nil {
				return mask.Catalog{}, fmt.Errorf("database %q: %w", db, err)
			}
		}
		objects, err := s.Objects(ctx)
		if err != nil {
			return mask.Catalog{}, fmt.Errorf("database %q: %w", db, err)
		}
		if err := s.readExpressions(ctx, objects); err != nil {
			return mask.Catalog{}, fmt.Errorf("database %q: %w", db, err)
		}
		cat.Databases[db] = CatalogTables(objects)
	}
	if len(dbs) > 1 {
		if err := s.Use(ctx, dbs[0]); err != nil {
			return mask.Catalog{}, fmt.Errorf("database %q: %w", dbs[0], err)
		}
	}
	return cat, nil
}

// CatalogTables turns what the source reads into what the rules are checked
// against.
func CatalogTables(objects []Object) []mask.CatalogTable {
	out := make([]mask.CatalogTable, len(objects))
	for i, o := range objects {
		t := mask.CatalogTable{Name: o.Name, View: o.View, Excluded: o.Excluded, NoData: o.NoData, OrderBy: o.OrderBy}
		for _, c := range o.Def.Columns {
			typeName := CatalogTypeName(c.DataType, c.Type)
			if c.JSON {
				typeName = "JSON"
			}
			t.Columns = append(t.Columns, mask.CatalogColumn{
				Name: c.Name, TypeName: typeName,
				ColumnType: c.Type, DataType: c.DataType, CharacterSet: c.CharacterSet,
				Collation: c.Collation, Nullable: c.Nullable, Generated: c.Generated, GenExpr: c.GenExpr,
			})
		}
		for _, ix := range o.Def.Indexes {
			ci := mask.CatalogIndex{Name: ix.Name, Unique: ix.Unique}
			for _, p := range ix.Parts {
				if p.Column == "" { // a functional key part has no column
					ci.Functional = true
					ci.Expressions = append(ci.Expressions, p.Expression)
					continue
				}
				ci.Columns = append(ci.Columns, p.Column)
				if p.Prefix {
					ci.PrefixColumns = append(ci.PrefixColumns, p.Column)
				}
			}
			t.Indexes = append(t.Indexes, ci)
		}
		for _, fk := range o.Def.ForeignKeys {
			t.ForeignKeys = append(t.ForeignKeys, mask.CatalogFK{
				Name: fk.Name, Columns: fk.Columns, RefDB: fk.RefSchema, RefTable: fk.RefTable, RefColumns: fk.RefColumns,
			})
		}
		for _, c := range o.Def.Checks {
			t.Checks = append(t.Checks, mask.CatalogCheck{Name: c.Name, Clause: c.Clause, NotEnforced: !c.Enforced})
		}
		for _, p := range o.Def.Partitions {
			t.Partitions = append(t.Partitions, mask.CatalogPartition{Method: p.Method, Expression: p.Expression, Sub: p.Sub})
		}
		out[i] = t
	}
	return out
}

// MaskTags reads, for each of dbs, the columns whose COMMENT holds a masking tag
// (mask.TagPrefix, B-194), in the order of the databases, then of the tables and
// the columns' positions. The server may match case-insensitively, so the tag is
// searched again in the text. It reads the catalog only.
func (s *Snapshot) MaskTags(ctx context.Context, dbs []string) (_ []mask.ColumnTag, err error) {
	defer func() { err = s.hint(err) }()
	var out []mask.ColumnTag
	for _, db := range dbs {
		rows, err := s.conn.QueryContext(ctx, "SELECT TABLE_NAME, COLUMN_NAME, COLUMN_COMMENT FROM information_schema.COLUMNS"+
			" WHERE TABLE_SCHEMA = ? AND COLUMN_COMMENT LIKE ? ORDER BY TABLE_NAME, ORDINAL_POSITION", db, "%"+mask.TagPrefix+"%")
		if err != nil {
			return nil, fmt.Errorf("database %q: %w", db, err)
		}
		for rows.Next() {
			var t mask.ColumnTag
			t.DB = db
			if err := rows.Scan(&t.Table, &t.Column, &t.Comment); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("database %q: %w", db, err)
			}
			if strings.Contains(t.Comment, mask.TagPrefix) {
				out = append(out, t)
			}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("database %q: %w", db, err)
		}
	}
	return out, nil
}
