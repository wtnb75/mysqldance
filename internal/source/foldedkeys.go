package source

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// CheckFoldedKeys fails if a row that will be output references a parent only
// under the collation of the column, and none with the same bytes: the mask
// hashes the bytes, so the two sides would get different values (B-222). It
// reads inside the snapshot the rows are dumped from, reports every such key at
// once and never a value. With no key it sends nothing. When it succeeds, the
// connection is left on the database it was on; after an error the run is over.
func (s *Snapshot) CheckFoldedKeys(ctx context.Context, keys []mask.FoldedKey) (err error) {
	if len(keys) == 0 {
		return nil
	}
	defer func() { err = s.hint(err) }()
	home := s.name
	defer func() {
		if err == nil && s.name != home {
			err = s.Use(ctx, home)
		}
	}()
	var broken []error
	for _, k := range keys {
		// The condition of --where is read with the child's database as the
		// default one, as the dump reads it.
		if s.name != k.DB {
			if err := s.Use(ctx, k.DB); err != nil {
				return fmt.Errorf("database %q: %w", k.DB, err)
			}
		}
		where := s.where.of(k.DB, k.Table)
		// The count sends nothing until it has read the whole child table.
		s.log.Info("checking the rows of a masked foreign key", "database", k.DB, "table", k.Table, "foreign_key", k.Name)
		var n int64
		if err := s.conn.QueryRowContext(ctx, foldedKeyQuery(k, where)).Scan(&n); err != nil {
			label := fmt.Sprintf("checking foreign key %q of %s.%s", k.Name, sqlvalue.QuoteIdent(k.DB), sqlvalue.QuoteIdent(k.Table))
			// The server's message may quote the condition of --where.
			var me *mysql.MySQLError
			if where != "" && errors.As(err, &me) {
				return fmt.Errorf("%s: the server returned error %d", label, me.Number)
			}
			return fmt.Errorf("%s: %w", label, err)
		}
		if n > 0 {
			broken = append(broken, fmt.Errorf("masking would break %d child row(s) of foreign key %q: %s.%s (%s) references %s.%s (%s), and they match a parent only under the collation of the column, not byte for byte",
				n, k.Name, sqlvalue.QuoteIdent(k.DB), sqlvalue.QuoteIdent(k.Table), columnList(k.Columns),
				sqlvalue.QuoteIdent(k.RefDB), sqlvalue.QuoteIdent(k.RefTable), columnList(k.RefColumns)))
		}
	}
	if len(broken) == 0 {
		return nil
	}
	return fmt.Errorf("mask rules: %w\nmake the child values equal their parent's byte for byte, or remove the rules from both sides of the key",
		errors.Join(broken...))
}

// noSubqueryCache turns off the subquery cache of MariaDB for one statement.
// The cache keys a correlated subquery by the outer values as the collation
// compares them, so the NOT EXISTS of foldedKeyQuery, which compares bytes,
// would get for 'abc' the answer it had for 'ABC'. MySQL reads this as a comment.
// MariaDB before 10.1 has no SET STATEMENT and fails the run here, rather than
// count wrongly.
const noSubqueryCache = "/*M! SET STATEMENT optimizer_switch='subquery_cache=off' FOR */ "

// parentAlias is the name the parent is given in foldedKeyQuery. It must not be
// the child's name, or it would hide the outer table from the subquery.
func parentAlias(child string) string {
	alias := "fk_parent"
	for strings.EqualFold(alias, child) {
		alias += "_"
	}
	return alias
}

// foldedKeyQuery counts the rows of the child of k that have a parent under the
// collation (EXISTS) and none with the same bytes (NOT EXISTS; a join would also
// count a child of a key that is not unique, which matches both spellings).
// where is the condition of --where on the child, or "". The child has no alias,
// so that the condition can name it.
func foldedKeyQuery(k mask.FoldedKey, where string) string {
	child := sqlvalue.QuoteIdent(k.DB) + "." + sqlvalue.QuoteIdent(k.Table)
	alias := sqlvalue.QuoteIdent(parentAlias(k.Table))
	var on, same []string
	for i := range k.Columns {
		c := child + "." + sqlvalue.QuoteIdent(k.Columns[i])
		p := alias + "." + sqlvalue.QuoteIdent(k.RefColumns[i])
		on = append(on, p+" = "+c)
		if k.Bytes[i] {
			same = append(same, "CAST("+p+" AS BINARY) = CAST("+c+" AS BINARY)")
		}
	}
	parent := "SELECT 1 FROM " + sqlvalue.QuoteIdent(k.RefDB) + "." + sqlvalue.QuoteIdent(k.RefTable) + " AS " + alias +
		" WHERE " + strings.Join(on, " AND ")
	q := noSubqueryCache + "SELECT COUNT(*) FROM " + child + " WHERE EXISTS (" + parent + ") AND NOT EXISTS (" + parent + " AND " + strings.Join(same, " AND ") + ")"
	if where != "" {
		q += " AND (" + where + ")"
	}
	return q
}
