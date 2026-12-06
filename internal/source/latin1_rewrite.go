package source

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"mysqldance/internal/latin1"
)

// latin1RewriteSupported reports whether version, a SELECT VERSION() result, is
// a MySQL 8.0 or 8.4: the servers on which the rewrite of --latin1-as-utf8 for
// --target mysql was checked against the column lines of SHOW CREATE TABLE
// (B-127, design 14.8). MariaDB and TiDB also report an 8.0 or an older number,
// so they are named out; 8.1 to 8.3 and 9.x are innovation releases that were not
// checked.
func latin1RewriteSupported(version string) bool {
	lower := strings.ToLower(version)
	if strings.Contains(lower, "mariadb") || strings.Contains(lower, "tidb") {
		return false
	}
	var major, minor int
	if n, _ := fmt.Sscanf(version, "%d.%d", &major, &minor); n != 2 {
		return false
	}
	return major == 8 && (minor == 0 || minor == 4)
}

// Latin1RewriteSupported reports whether the server is one on which the schema of
// a latin1 column can be rewritten to utf8mb4 (B-127): MySQL 8.0 or 8.4.
func (s *Snapshot) Latin1RewriteSupported() bool { return latin1RewriteSupported(s.version) }

// Latin1Details reads, for each of dbs, what the rewrite of the latin1 columns
// needs and the catalog does not hold (B-127): the DEFAULT and COMMENT of each
// latin1 column, and the generation expression of each generated column. The
// result is keyed as the catalog spells the names. It reads the catalog only, and
// is for the servers Latin1RewriteSupported accepts.
func (s *Snapshot) Latin1Details(ctx context.Context, dbs []string) (_ latin1.Details, err error) {
	defer func() { err = s.hint(err) }()
	out := latin1.Details{}
	for _, db := range dbs {
		if err := s.latin1DetailsOf(ctx, db, out); err != nil {
			return nil, fmt.Errorf("database %q: %w", db, err)
		}
	}
	return out, nil
}

func (s *Snapshot) latin1DetailsOf(ctx context.Context, db string, out latin1.Details) error {
	rows, err := s.conn.QueryContext(ctx, "SELECT TABLE_NAME, COLUMN_NAME, COLUMN_DEFAULT, COALESCE(COLUMN_COMMENT, ''),"+
		" COALESCE(GENERATION_EXPRESSION, '') FROM information_schema.COLUMNS"+
		" WHERE TABLE_SCHEMA = ? AND (CHARACTER_SET_NAME = 'latin1' OR COALESCE(GENERATION_EXPRESSION, '') <> '')"+
		" ORDER BY TABLE_NAME, ORDINAL_POSITION", db)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, column, comment, expr string
		var def sql.NullString
		if err := rows.Scan(&table, &column, &def, &comment, &expr); err != nil {
			return err
		}
		ex := latin1.Extra{Comment: comment, GenExpr: expr}
		if def.Valid {
			ex.Default = &def.String
		}
		out[latin1.Column{DB: db, Table: table, Column: column}] = ex
	}
	return rows.Err()
}
