package mask

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"mysqldance/internal/sqlvalue"
)

// deriveTransform writes a column that is made from another column of the same
// row, from the value that column has after its own rule (B-187): `email_lower`
// is the lower case of the masked `email`, `email_sha256` its SHA-256. The
// derivations in via are applied from left to right.
//
// It uses no key, because the value it reads is already masked, so there is no
// salt and no domain. It BreaksKeys and is UniqueChecked: lower, upper and trim
// can give two rows one value, so a unique index on the column is compared after
// the transform. It is refused on the primary key and the ordering key because the
// acceptance condition of B-187 says so, not because it cannot work: the value is
// made in the per-row transform, before the rows are sorted (B-171). Allowing it is
// a separate item; see checkDerive.
var deriveTransform = Transform{
	Name: "derive",
	Args: []ArgDef{
		{Name: "from", Kind: ArgString, Required: true},
		{Name: "via", Kind: ArgStringList, Required: true},
	},
	Types:         shapeTypes,
	Version:       1,
	BreaksKeys:    true,
	UniqueChecked: true,
	NoDomain:      true,
	Derived:       true,
	Build:         buildDerive,
}

// deriveStep is one derivation. hexLen is the length of what it writes when that
// does not depend on its input (a hash), else 0.
type deriveStep struct {
	hexLen int
	// run gets the value and the environment of the column and returns the new
	// value. It may return its input.
	run func(in []byte, env *deriveEnv) ([]byte, error)
}

// deriveEnv is what the steps need to know about the columns, copied out of the
// BuildContext so that the Func does not keep the catalog alive.
type deriveEnv struct {
	// column is the derived column, from the column it is made from; srcWide is
	// whether the character set of the source is known to hold what a case
	// mapping may write.
	column, from string
	srcWide      bool
}

var deriveSteps = map[string]deriveStep{
	"lower": {run: func(in []byte, env *deriveEnv) ([]byte, error) {
		if err := env.checkText(in, "lower"); err != nil {
			return nil, err
		}
		return bytes.ToLower(in), nil
	}},
	"upper": {run: func(in []byte, env *deriveEnv) ([]byte, error) {
		if err := env.checkText(in, "upper"); err != nil {
			return nil, err
		}
		return bytes.ToUpper(in), nil
	}},
	// trim removes the spaces (U+0020) at both ends, as TRIM() of the server does by
	// default, and nothing else.
	"trim": {run: func(in []byte, _ *deriveEnv) ([]byte, error) {
		return bytes.Trim(in, " "), nil
	}},
	"sha256": {hexLen: 2 * sha256.Size, run: func(in []byte, _ *deriveEnv) ([]byte, error) {
		s := sha256.Sum256(in)
		return []byte(hex.EncodeToString(s[:])), nil
	}},
	"md5": {hexLen: 2 * md5.Size, run: func(in []byte, _ *deriveEnv) ([]byte, error) {
		s := md5.Sum(in)
		return []byte(hex.EncodeToString(s[:])), nil
	}},
	"sha1": {hexLen: 2 * sha1.Size, run: func(in []byte, _ *deriveEnv) ([]byte, error) {
		s := sha1.Sum(in)
		return []byte(hex.EncodeToString(s[:])), nil
	}},
}

// deriveStepNames lists the derivations for the messages, in a fixed order.
const deriveStepNames = "lower, upper, trim, sha256, md5, sha1"

// checkText refuses a value that a case mapping cannot be applied to without a
// guess: bytes that are not UTF-8, or a non-ASCII character in a character set
// that is not known to hold the characters the mapping writes.
func (e *deriveEnv) checkText(in []byte, step string) error {
	if !utf8.Valid(in) {
		return fmt.Errorf("a value of column %q is not valid UTF-8, so it cannot be changed by %s", e.from, step)
	}
	if !e.srcWide && hasNonASCII(in) {
		return fmt.Errorf("a value of column %q has a character other than ASCII, but its character set is not known to hold the characters %s writes (only utf8mb4, utf8mb3 and utf8 are)", e.from, step)
	}
	return nil
}

func hasNonASCII(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return true
		}
	}
	return false
}

// holdsCharset reports whether valid UTF-8 text can be stored in a column of the
// character set: any character in utf8mb4, one of the basic multilingual plane
// in utf8mb3 and utf8, and ASCII only in the others (not known to hold more).
func holdsCharset(b []byte, charset string) bool {
	switch strings.ToLower(charset) {
	case "utf8mb4":
		return true
	case "utf8mb3", "utf8":
		for _, c := range b {
			if c >= 0xF0 { // the lead byte of a four-byte character
				return false
			}
		}
		return true
	}
	return !hasNonASCII(b)
}

func wideCharset(cs string) bool {
	switch strings.ToLower(cs) {
	case "utf8mb4", "utf8mb3", "utf8":
		return true
	}
	return false
}

// deriveCapacity returns how much a column of a string type holds: the unit is
// characters for CHAR and VARCHAR and bytes for the TEXT types. ok is false when
// it is not known (LONGTEXT is not limited here).
func deriveCapacity(c Column) (n int, bytesUnit, ok bool) {
	switch strings.ToLower(c.DataType) {
	case "char", "varchar":
		if p := typeParams(strings.ToLower(c.ColumnType)); len(p) == 1 {
			return p[0], false, true
		} else if strings.EqualFold(c.DataType, "char") && len(p) == 0 {
			return 1, false, true // CHAR with no length holds one character
		}
	case "tinytext", "text", "mediumtext":
		return textBytes[strings.ToLower(c.DataType)], true, true
	}
	return 0, false, false
}

func buildDerive(c BuildContext) (Func, error) {
	from, _ := c.Args["from"].(string)
	names, _ := c.Args["via"].([]string)
	if from == "" {
		return nil, errors.New("from must name a column")
	}
	if strings.EqualFold(from, c.Column.Name) {
		return nil, fmt.Errorf("column %q cannot be made from itself", c.Column.Name)
	}
	src := -1
	var srcCol Column
	for _, col := range c.Columns {
		if strings.EqualFold(col.Name, from) {
			src, srcCol = col.Index, col
			break
		}
	}
	if src < 0 {
		return nil, fmt.Errorf("no such column %q to derive from (a generated column is not output, so it cannot be used)", from)
	}
	if !slices.Contains(shapeTypes, normalizeType(wholeColumnType(srcCol.TypeName, srcCol.DataType))) {
		return nil, fmt.Errorf("column %q is of type %s, but derive reads only CHAR, VARCHAR and TEXT columns", srcCol.Name, srcCol.TypeName)
	}
	if srcCol.Nullable && !c.Column.Nullable {
		return nil, fmt.Errorf("column %q can be NULL but column %q cannot, so a NULL in it could not be derived", srcCol.Name, c.Column.Name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("via must name at least one derivation (%s)", deriveStepNames)
	}
	steps := make([]deriveStep, len(names))
	fixedLen := 0
	for i, n := range names {
		s, ok := deriveSteps[n]
		if !ok {
			return nil, fmt.Errorf("via: unknown derivation %q (known: %s)", n, deriveStepNames)
		}
		steps[i] = s
		// The output of a hash is hex of a fixed length, and the steps after it
		// (lower, upper, trim) keep it.
		if s.hexLen > 0 {
			fixedLen = s.hexLen
		}
	}
	capacity, bytesUnit, known := deriveCapacity(c.Column)
	if fixedLen > 0 && known && fixedLen > capacity {
		return nil, fmt.Errorf("the value derived by via is always %d characters long, which does not fit column %q (%s)", fixedLen, c.Column.Name, c.Column.ColumnType)
	}
	env := &deriveEnv{column: c.Column.Name, from: srcCol.Name, srcWide: wideCharset(srcCol.CharacterSet)}
	dstCharset := c.Column.CharacterSet
	dstType := c.Column.ColumnType
	return func(in Input) (sqlvalue.Value, error) {
		v := in.Row[src]
		if v.IsNull() {
			return sqlvalue.NewValue(in.Value.Type(), nil, true), nil
		}
		cur := v.Bytes()
		for _, s := range steps {
			var err error
			if cur, err = s.run(cur, env); err != nil {
				return sqlvalue.Value{}, err
			}
		}
		if !holdsCharset(cur, dstCharset) {
			return sqlvalue.Value{}, fmt.Errorf("the derived value has a character that the character set %s of column %q does not hold (only utf8mb4 holds every character, utf8mb3 and utf8 only those of the basic multilingual plane, and no other character set is known to hold more than ASCII)", dstCharset, env.column)
		}
		if known {
			n := utf8.RuneCount(cur)
			if bytesUnit {
				n = len(cur)
			}
			if n > capacity {
				return sqlvalue.Value{}, fmt.Errorf("the derived value does not fit column %q (%s)", env.column, dstType)
			}
		}
		// The steps may return their input, which is a value of the row: copy.
		return sqlvalue.NewValue(in.Value.Type(), bytes.Clone(cur), false), nil
	}, nil
}

// checkDerive checks what a derive rule needs of the table, which Build cannot
// see: the column it reads has a rule of its own (keep is one: otherwise
// the column would be derived from a value nobody decided about), is not a
// derived column (no chain), and the derived column is not a key the rows are
// sorted or compared by.
func (c Catalog) checkDerive(db string, tbl CatalogTable, col CatalogColumn, rule Rule, reg *Registry, byColumn map[string]Rule) error {
	from, _ := rule.Args["from"].(string)
	if strings.EqualFold(from, col.Name) {
		return fmt.Errorf("column %q cannot be made from itself", col.Name)
	}
	if containsFold(tbl.OrderBy, col.Name) || slices.ContainsFunc(tbl.Indexes, func(ix CatalogIndex) bool {
		return ix.Name == "PRIMARY" && containsFold(ix.Columns, col.Name)
	}) {
		return fmt.Errorf("transform %q cannot be used on column %q of table %q: it is part of the primary key or of the key the rows are ordered by", rule.Use, col.Name, tbl.Name)
	}
	// Two derive rules with the same arguments read different columns of their own
	// tables, so "the same rule on both sides" (checkKeys) does not keep a key whole.
	if name := fkOf(tbl, col.Name); name != "" {
		return fmt.Errorf("transform %q cannot be used on column %q of table %q: it is part of the foreign key %q", rule.Use, col.Name, tbl.Name, name)
	}
	if refs := c.referencingKeys(db, tbl, col.Name); len(refs) > 0 {
		return fmt.Errorf("transform %q cannot be used on column %q of table %q: it is referenced by the foreign key %q of table %s.%s", rule.Use, col.Name, tbl.Name, refs[0].fk.Name, refs[0].db, refs[0].table.Name)
	}
	var src *CatalogColumn
	for i := range tbl.Columns {
		if strings.EqualFold(tbl.Columns[i].Name, from) {
			src = &tbl.Columns[i]
			break
		}
	}
	switch {
	case src == nil:
		return fmt.Errorf("no such column %q in table %q to derive column %q from", from, tbl.Name, col.Name)
	case src.Generated:
		return fmt.Errorf("column %q of table %q is generated, so it is not output and column %q cannot be derived from it", src.Name, tbl.Name, col.Name)
	}
	other, has := byColumn[c.normKey(db, tbl.Name, src.Name)]
	// Only a rule of the column itself counts, not the DB.TABLE.* keep (review ledger R-256).
	if !has || other.Use == "" {
		return fmt.Errorf("column %q of table %q has no rule, so column %q cannot be derived from it: give it a rule (\"use: keep\" if it needs no masking)", src.Name, tbl.Name, col.Name)
	}
	if t, ok := reg.Lookup(other.Use); ok && t.Derived {
		return fmt.Errorf("column %q of table %q is itself a derive column, and a derived column cannot be made from another (no chains)", src.Name, tbl.Name)
	}
	return nil
}
