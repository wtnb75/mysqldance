package latin1

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mysqldance/internal/mask"
)

// collations is the table of design 14.5: the utf8mb4 collation a latin1
// collation is rewritten to. A collation that is not here has no safe image, so
// a column that uses it is an error, not a guess.
var collations = map[string]string{
	"latin1_swedish_ci": "utf8mb4_general_ci",
	"latin1_general_ci": "utf8mb4_general_ci",
	"latin1_bin":        "utf8mb4_bin",
}

// TargetCollation returns the utf8mb4 collation that a column declared with the
// latin1 collation from is rewritten to (B-127).
func TargetCollation(from string) (string, error) {
	to, ok := collations[strings.ToLower(from)]
	if !ok {
		return "", fmt.Errorf("collation %q has no utf8mb4 counterpart in the table of design 14.5 (latin1_swedish_ci, latin1_general_ci and latin1_bin have one)", from)
	}
	return to, nil
}

// Extra is what a rewrite needs to know of a column beyond the mask catalog,
// from information_schema.COLUMNS.
type Extra struct {
	// Default is COLUMN_DEFAULT, nil for none.
	Default *string
	// Comment is COLUMN_COMMENT.
	Comment string
	// GenExpr is GENERATION_EXPRESSION, empty for a column that is not generated.
	GenExpr string
}

// Details holds the Extra of the columns of the dumped databases, keyed as the
// catalog spells them. A column without an entry has an empty Extra.
type Details map[Column]Extra

// Rewrite is one column whose declaration becomes utf8mb4 (B-127): Type is its
// COLUMN_TYPE, From its latin1 collation and To the collation it gets.
type Rewrite struct {
	Column
	Type, From, To string
}

func (c Column) String() string { return c.DB + "." + c.Table + "." + c.Column }

func nonASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// CheckRewrite decides how the declarations of cols change and checks that the
// change is safe. It reads only the catalog and details, never the data. Every
// problem is reported, together:
//   - a column whose collation is not in the table of design 14.5;
//   - a column whose DEFAULT, COMMENT, or ENUM or SET members have a non-ASCII
//     character (the rewrite does not convert them; the message names the column,
//     never the value);
//   - a latin1 generated column that reads a rewritten column, directly or through
//     other generated columns (a restore changes its value with only a warning);
//   - a foreign key with one side rewritten and the other not, or whose parent is
//     not in the dump while the child is rewritten.
func CheckRewrite(cols []Column, cat mask.Catalog, details Details) ([]Rewrite, error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	rewritten := map[string]bool{}
	byTable := map[string]map[string]bool{} // (db, table) -> lower-cased column names
	var out []Rewrite
	for _, c := range cols {
		cc, ok := catalogColumn(cat, c)
		if !ok {
			fail("column %s is not in the catalog", c)
			continue
		}
		rewritten[catKey(cat, c.DB, c.Table, c.Column)] = true
		tk := catKey(cat, c.DB, c.Table, "")
		if byTable[tk] == nil {
			byTable[tk] = map[string]bool{}
		}
		byTable[tk][strings.ToLower(c.Column)] = true

		// No size check on purpose (R-B127-1): the bytes of a value do not change, so
		// a TEXT column keeps its byte limit; only VARCHAR(n) / CHAR(n) can grow, and
		// the restore stops on that (design 14.5).
		to, err := TargetCollation(cc.Collation)
		if err != nil {
			fail("column %s: %v", c, err)
			continue
		}
		ex := details[c]
		switch {
		case ex.Default != nil && nonASCII(*ex.Default):
			fail("column %s: its DEFAULT has a non-ASCII character, which the rewrite to utf8mb4 would not convert", c)
		case nonASCII(ex.Comment):
			fail("column %s: its COMMENT has a non-ASCII character, which the rewrite to utf8mb4 would not convert", c)
		case nonASCII(cc.ColumnType):
			fail("column %s: its type (the members of an ENUM or SET) has a non-ASCII character, which the rewrite to utf8mb4 would not convert", c)
		}
		out = append(out, Rewrite{Column: c, Type: cc.ColumnType, From: cc.Collation, To: to})
	}

	errs = append(errs, checkGenerated(cat, details, byTable)...)
	errs = append(errs, checkForeignKeys(cat, rewritten)...)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

func catalogColumn(cat mask.Catalog, c Column) (mask.CatalogColumn, bool) {
	for _, t := range cat.Databases[c.DB] {
		if t.Name != c.Table {
			continue
		}
		for _, cc := range t.Columns {
			if cc.Name == c.Column {
				return cc, true
			}
		}
	}
	return mask.CatalogColumn{}, false
}

// catKey spells a database, table and column as one comparable string: a database
// and a table follow the server's rule for the case of names, a column never does.
func catKey(cat mask.Catalog, db, table, column string) string {
	if cat.FoldTableCase {
		db, table = strings.ToLower(db), strings.ToLower(table)
	}
	return db + "\x00" + table + "\x00" + strings.ToLower(column)
}

// checkGenerated reports each latin1 generated column that reads a rewritten
// column, directly or through other generated columns. A column is found by its
// quoted name in GENERATION_EXPRESSION, so a name that only looks like a
// reference is an error too (it is never a silent pass).
func checkGenerated(cat mask.Catalog, details Details, byTable map[string]map[string]bool) []error {
	var errs []error
	for _, db := range slices.Sorted(maps.Keys(cat.Databases)) {
		for _, t := range cat.Databases[db] {
			tainted := byTable[catKey(cat, db, t.Name, "")]
			if len(tainted) == 0 || t.View {
				continue
			}
			tainted = maps.Clone(tainted)
			for changed := true; changed; {
				changed = false
				for _, c := range t.Columns {
					lower := strings.ToLower(c.Name)
					if !c.Generated || tainted[lower] {
						continue
					}
					expr := strings.ToLower(details[Column{DB: db, Table: t.Name, Column: c.Name}].GenExpr)
					for name := range tainted {
						if strings.Contains(expr, "`"+strings.ReplaceAll(name, "`", "``")+"`") {
							tainted[lower] = true
							changed = true
							break
						}
					}
				}
			}
			for _, c := range t.Columns {
				lower := strings.ToLower(c.Name)
				if c.Generated && tainted[lower] && strings.EqualFold(c.CharacterSet, "latin1") {
					errs = append(errs, fmt.Errorf("generated column %s.%s.%s is latin1 and reads a column that is rewritten to utf8mb4, directly or through another generated column: a restore would change its values",
						db, t.Name, c.Name))
				}
			}
		}
	}
	return errs
}

// checkForeignKeys reports each foreign key of a table that is output whose two
// columns of a pair are not both rewritten or both left alone, and each key
// whose parent is not in the dump while the child column is rewritten.
func checkForeignKeys(cat mask.Catalog, rewritten map[string]bool) []error {
	var errs []error
	for _, db := range slices.Sorted(maps.Keys(cat.Databases)) {
		for _, t := range cat.Databases[db] {
			// A view and a table left out have no foreign key in the output.
			if t.View || t.Excluded {
				continue
			}
			for _, fk := range t.ForeignKeys {
				parentOutput := parentIsOutput(cat, fk)
				for i, child := range fk.Columns {
					if i >= len(fk.RefColumns) {
						break
					}
					c := rewritten[catKey(cat, db, t.Name, child)]
					p := rewritten[catKey(cat, fk.RefDB, fk.RefTable, fk.RefColumns[i])]
					switch {
					case c && !parentOutput:
						errs = append(errs, fmt.Errorf("foreign key %s: column %s.%s.%s is rewritten to utf8mb4, but its parent %s.%s is not in the dump",
							fk.Name, db, t.Name, child, fk.RefDB, fk.RefTable))
					case c != p:
						errs = append(errs, fmt.Errorf("foreign key %s: column %s.%s.%s and its parent column %s.%s.%s must both be rewritten to utf8mb4 or both left alone",
							fk.Name, db, t.Name, child, fk.RefDB, fk.RefTable, fk.RefColumns[i]))
					}
				}
			}
		}
	}
	return errs
}

// parentIsOutput reports whether the table a foreign key refers to is a table of
// the dump whose schema is output.
func parentIsOutput(cat mask.Catalog, fk mask.CatalogFK) bool {
	for db, tables := range cat.Databases {
		if !sameName(fk.RefDB, db, cat.FoldTableCase) {
			continue
		}
		for _, t := range tables {
			if sameName(fk.RefTable, t.Name, cat.FoldTableCase) {
				return !t.View && !t.Excluded
			}
		}
	}
	return false
}
