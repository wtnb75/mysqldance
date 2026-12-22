package mask

import (
	"slices"
	"strings"
)

// FoldedKey is a foreign key whose two sides are masked and whose columns the
// server may match although their bytes differ (B-222). The names are the
// catalog's spelling; DB and Table are the child's.
type FoldedKey struct {
	Name      string
	DB, Table string
	Columns   []string
	RefDB     string
	RefTable  string
	// RefColumns pairs with Columns. Bytes is true for a pair whose values must
	// also be equal byte for byte, since the transform hashes their bytes.
	RefColumns []string
	Bytes      []bool
}

// FoldedKeys returns the foreign keys to look for such rows in, ordered by the
// name of the database, then as the catalog lists them. It expects rules that
// Resolve accepted, so the two sides of a transformed column have the same rule.
//
// A key is listed when a column of it that is compared byte for byte has a
// collation that is not binary. A column is compared byte for byte when both
// sides are transformed, it has a collation, and the transform does not give
// bytes that the collation matches one output: hash_uuid and hash_ulid read
// either case as the same id, fixed writes one value and nullify writes NULL (a
// child with a NULL references nothing, so such a key is not listed at all).
func (r *Rules) FoldedKeys(cat Catalog, reg *Registry) []FoldedKey {
	byColumn := r.columnRules(cat)
	// transform returns the transform that changes the column, or "".
	transform := func(db, table, column string) string {
		rule, has := byColumn[cat.normKey(db, table, column)]
		if !has || rule.Use == "" || len(rule.Paths) > 0 {
			return ""
		}
		if t, ok := reg.Lookup(rule.Use); !ok || t.NoChange {
			return ""
		}
		return rule.Use
	}
	dbs := make([]string, 0, len(cat.Databases))
	for name := range cat.Databases {
		dbs = append(dbs, name)
	}
	slices.Sort(dbs)
	var out []FoldedKey
	for _, db := range dbs {
		for _, tbl := range cat.Databases[db] {
			if tbl.rowsNotOutput() {
				continue
			}
			for _, fk := range tbl.ForeignKeys {
				refDB, parent := cat.parentOf(fk)
				if parent == nil || len(fk.Columns) != len(fk.RefColumns) {
					continue
				}
				k := FoldedKey{
					Name: fk.Name, DB: db, Table: tbl.Name, Columns: fk.Columns,
					RefDB: refDB, RefTable: parent.Name, RefColumns: fk.RefColumns,
					Bytes: make([]bool, len(fk.Columns)),
				}
				folded, nulled := false, false
				for i, column := range fk.Columns {
					use := transform(db, tbl.Name, column)
					// A nullified child column needs no rule on the parent.
					if use == "nullify" {
						nulled = true
						continue
					}
					if use == "" || transform(refDB, parent.Name, fk.RefColumns[i]) == "" {
						continue
					}
					switch use {
					case "fixed", "hash_uuid", "hash_ulid":
					default:
						collation := collationOf(tbl, column)
						k.Bytes[i] = collation != ""
						folded = folded || (collation != "" && !binaryCollation(collation))
					}
				}
				if folded && !nulled {
					out = append(out, k)
				}
			}
		}
	}
	return out
}

// parentOf finds the table that fk references among those that put rows in the
// output, with the catalog's spelling of its database; nil when there is none.
func (c Catalog) parentOf(fk CatalogFK) (string, *CatalogTable) {
	name, tables, ok := c.database(fk.RefDB)
	if !ok {
		return "", nil
	}
	for i := range tables {
		if c.sameTable(tables[i].Name, fk.RefTable) && !tables[i].rowsNotOutput() {
			return name, &tables[i]
		}
	}
	return "", nil
}

func collationOf(tbl CatalogTable, column string) string {
	for _, c := range tbl.Columns {
		if strings.EqualFold(c.Name, column) {
			return c.Collation
		}
	}
	return ""
}

// binaryCollation reports whether the collation compares code points or bytes
// (binary, or a name that ends in _bin). Some _bin collations still ignore
// trailing spaces (PAD SPACE); those are left out by decision (B-222).
func binaryCollation(name string) bool {
	name = strings.ToLower(name)
	return name == "binary" || strings.HasSuffix(name, "_bin")
}
