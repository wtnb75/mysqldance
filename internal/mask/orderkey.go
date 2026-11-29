package mask

import (
	"fmt"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// KeyKind says how the dump compares the values of a key column: the way the
// server orders them in a key, which the dump can reproduce for these two kinds
// only.
type KeyKind int

const (
	// KeyOther is every other type (DECIMAL, FLOAT, BIT, dates, ENUM, binary...).
	KeyOther KeyKind = iota
	// KeyString is a character type, compared as binary (CAST(col AS BINARY)),
	// never by collation.
	KeyString
	// KeyInt is an integer type, compared as a number.
	KeyInt
)

// stringKeyTypes are the DATA_TYPE values of key columns compared as binary
// in ORDER BY, so collations cannot change the order. Values distinct under a
// unique key's collation always differ in bytes, so the order stays total.
// The session pins max_sort_length to its maximum (sessionPrelude) as a
// precaution: with the default of 1024 bytes no ascending order was seen to
// break (MariaDB 10.11, keys sharing 1100 bytes), only a descending one, which
// dump does not use (B-144). A unique key is decided within its first 3072
// bytes (the index limit), well under the maximum, even for a TEXT column.
// ENUM/SET sort by their member index, which is already collation-independent,
// but the dump does not reproduce that order, so they are KeyOther here.
var stringKeyTypes = map[string]bool{
	"char": true, "varchar": true,
	"tinytext": true, "text": true, "mediumtext": true, "longtext": true,
}

var intKeyTypes = map[string]bool{
	"tinyint": true, "smallint": true, "mediumint": true, "int": true, "bigint": true,
}

// KeyKindOf returns how a key column of the information_schema DATA_TYPE is
// compared.
func KeyKindOf(dataType string) KeyKind {
	switch dt := strings.ToLower(dataType); {
	case stringKeyTypes[dt]:
		return KeyString
	case intKeyTypes[dt]:
		return KeyInt
	}
	return KeyOther
}

// KeyPart is a column of the key that orders the rows of a table, for a table
// whose rows the dump sorts itself after the mask: its position in a row, how it
// is compared, and whether an integer is unsigned.
type KeyPart struct {
	Column   string
	Position int
	Kind     KeyKind
	Unsigned bool
}

// noteReorder records that a UniqueChecked transform was planned for a column of
// the ordering key of tbl, so the rows of the table are sorted by the new key.
func (p *Plan) noteReorder(db string, tbl CatalogTable) {
	if p.reorders == nil {
		p.reorders = map[string]CatalogTable{}
	}
	p.reorders[planKey(db, tbl.Name)] = tbl
}

// reorderParts builds the key columns of a table that is sorted after the mask.
// checkSortable has accepted the table, so every column is there and of a kind
// the dump can compare.
func reorderParts(tbl CatalogTable) []KeyPart {
	cols := tableColumns(&tbl)
	parts := make([]KeyPart, 0, len(tbl.OrderBy))
	for _, name := range tbl.OrderBy {
		c := columnOf(cols, name)
		cc := catalogColumnOf(tbl, name)
		parts = append(parts, KeyPart{
			Column: c.Name, Position: c.Index, Kind: KeyKindOf(cc.DataType),
			Unsigned: strings.Contains(strings.ToLower(cc.ColumnType), "unsigned"),
		})
	}
	return parts
}

func catalogColumnOf(tbl CatalogTable, name string) CatalogColumn {
	for _, c := range tbl.Columns {
		if strings.EqualFold(c.Name, name) {
			return c
		}
	}
	return CatalogColumn{Name: name}
}

// utf8OrderCharset reports whether the byte order of a column of the character
// set is the byte order of the same text in UTF-8, which is what the dump sorts
// by: ASCII and the UTF-8 sets only. latin1 is not (its bytes 0x80 to 0x9F are
// not U+0080 to U+009F), nor are the multi-byte sets (sjis, gbk...) and UTF-16.
func utf8OrderCharset(name string) bool {
	switch strings.ToLower(name) {
	case "ascii", "utf8", "utf8mb3", "utf8mb4":
		return true
	}
	return false
}

// checkSortable checks that the dump can sort the rows of tbl by its ordering key
// the way the server does, because a transform on the key changes the order: every
// column of the key must be in the rows (not generated) and of a character or an
// integer type. It refuses before the dump rather than write the rows in an order
// that is not the server's. The message names the column and its type, never a
// value.
func checkSortable(tbl CatalogTable, col CatalogColumn, t Transform) error {
	for _, name := range tbl.OrderBy {
		c := catalogColumnOf(tbl, name)
		switch {
		case c.Generated:
			return fmt.Errorf("transform %q cannot be used on column %q of table %q: the rows are sorted by the new key, and the key has the generated column %q, which is not in the rows",
				t.Name, col.Name, tbl.Name, c.Name)
		case KeyKindOf(c.DataType) == KeyOther:
			return fmt.Errorf("transform %q cannot be used on column %q of table %q: the rows are sorted by the new key, and the dump cannot sort the key column %q (type %s) the way the server does (only character and integer columns)",
				t.Name, col.Name, tbl.Name, c.Name, c.ColumnType)
		case KeyKindOf(c.DataType) == KeyString && !utf8OrderCharset(c.CharacterSet):
			return fmt.Errorf("transform %q cannot be used on column %q of table %q: the rows are sorted by the new key, and the dump cannot sort the key column %q of character set %q the way the server does (only ascii, utf8, utf8mb3 and utf8mb4)",
				t.Name, col.Name, tbl.Name, c.Name, c.CharacterSet)
		}
	}
	return nil
}

// Reorder returns the key columns of a table whose ordering key is transformed,
// so that its rows must be sorted by the new values after the read, or nil for
// a table that the server orders. cols are the columns of the rows, as for Table:
// the positions must still be those of the columns they were made for.
func (p *Plan) Reorder(db, table string, cols []sqlvalue.Column) ([]KeyPart, error) {
	if p == nil {
		return nil, nil
	}
	tbl, ok := p.reorders[planKey(db, table)]
	if !ok {
		return nil, nil
	}
	parts := reorderParts(tbl)
	for _, kp := range parts {
		if kp.Position < 0 || kp.Position >= len(cols) || !strings.EqualFold(cols[kp.Position].Name, kp.Column) {
			return nil, fmt.Errorf("key column %q is not where it was when the rules were checked", kp.Column)
		}
	}
	return parts, nil
}
