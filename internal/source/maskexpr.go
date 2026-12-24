package source

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// readExpressions fills, in the definitions of the objects of the current
// database, the texts of the generation expressions and of the expression key
// parts. Only the masking rules read them (B-221), so Defs leaves them empty.
// Each query is sent only when the database has what it asks for: a server
// without generated columns (MySQL 5.6, 5.5) or without expression key parts
// (MySQL 5.x, MariaDB) may lack the column of information_schema.
//
// A text of a table with a unique index that the server does not give is an
// error: the rules could not tell what the index reads.
func (s *Snapshot) readExpressions(ctx context.Context, objects []Object) error {
	byName := map[string]*TableDef{}
	generated, functional := false, false
	for i := range objects {
		d := &objects[i].Def
		byName[objects[i].Name] = d
		generated = generated || slices.ContainsFunc(d.Columns, func(c ColumnDef) bool { return c.Generated })
		for _, ix := range d.Indexes {
			functional = functional || slices.ContainsFunc(ix.Parts, func(p IndexPart) bool { return p.Column == "" })
		}
	}
	if generated {
		if err := s.readGenerationExpressions(ctx, byName); err != nil {
			return fmt.Errorf("read the generation expressions: %w", err)
		}
	}
	if functional {
		if err := s.readIndexExpressions(ctx, byName); err != nil {
			return fmt.Errorf("read the index expressions: %w", err)
		}
	}
	for _, o := range objects {
		if !slices.ContainsFunc(o.Def.Indexes, func(ix IndexDef) bool { return ix.Unique }) {
			continue
		}
		for _, c := range o.Def.Columns {
			if c.Generated && c.GenExpr == "" {
				return fmt.Errorf("the server gives no expression for the generated column %q of table %q", c.Name, o.Name)
			}
		}
		for _, ix := range o.Def.Indexes {
			if ix.Unique && slices.ContainsFunc(ix.Parts, func(p IndexPart) bool { return p.Column == "" && p.Expression == "" }) {
				return fmt.Errorf("the server gives no expression for a key part of the unique index %q of table %q", ix.Name, o.Name)
			}
		}
	}
	return nil
}

func (s *Snapshot) readGenerationExpressions(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, "SELECT TABLE_NAME, COLUMN_NAME, GENERATION_EXPRESSION FROM information_schema.COLUMNS"+
		" WHERE TABLE_SCHEMA = ? AND GENERATION_EXPRESSION <> ''", s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, column, expr string
		if err := rows.Scan(&table, &column, &expr); err != nil {
			return err
		}
		d, ok := defs[table]
		if !ok {
			continue
		}
		if i := slices.IndexFunc(d.Columns, func(c ColumnDef) bool { return c.Name == column }); i >= 0 {
			// Escaped like CHECK_CLAUSE where the server does that; a text that is
			// not escaped comes back as it is.
			d.Columns[i].GenExpr = unescapeCheckClause(expr)
		}
	}
	return rows.Err()
}

func (s *Snapshot) readIndexExpressions(ctx context.Context, defs map[string]*TableDef) error {
	rows, err := s.conn.QueryContext(ctx, "SELECT TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX, EXPRESSION FROM information_schema.STATISTICS"+
		" WHERE TABLE_SCHEMA = ? AND EXPRESSION IS NOT NULL", s.name)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, index string
		var seq int
		var expr sql.NullString
		if err := rows.Scan(&table, &index, &seq, &expr); err != nil {
			return err
		}
		d, ok := defs[table]
		if !ok {
			continue
		}
		// The parts are in SEQ_IN_INDEX order, from 1.
		i := slices.IndexFunc(d.Indexes, func(ix IndexDef) bool { return ix.Name == index })
		if i >= 0 && seq >= 1 && seq <= len(d.Indexes[i].Parts) {
			d.Indexes[i].Parts[seq-1].Expression = unescapeCheckClause(expr.String)
		}
	}
	return rows.Err()
}
