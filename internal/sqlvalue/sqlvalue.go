// Package sqlvalue formats values read from MySQL as SQL literals.
package sqlvalue

import (
	"math/big"
	"strings"
)

// Column describes a source column.
type Column struct {
	Name string
	// TypeName is database/sql's ColumnType.DatabaseTypeName().
	TypeName string
	// CharacterSet is the column's CHARACTER_SET_NAME, or "" for a column that
	// has none (a number, a date, a binary string) or when it is not known.
	CharacterSet string
	// Latin1Encoding (B-260) is the encoding of a latin1 column that holds
	// text: "" when the column is read as latin1, else "utf8", "cp932" or
	// "eucjp" (the values of latin1.Encoding; this package cannot import
	// latin1 without a cycle through mask). The column is read as its bytes and
	// decoded to UTF-8 text, which the mask, writer and sorter see.
	Latin1Encoding string
}

// Value is one cell read from the source: the column's type name, the bytes the
// MySQL text protocol delivered, and whether the cell is NULL. It carries no
// dialect; Literal renders it for MySQL, and writers for other DBMSs can render
// it their own way. The fields are private so that only NewValue and
// NewValueWithOriginal and NewValueWithLostOriginal build one (review ledger
// R-047).
//
// A cell of a column whose character set has codes that utf8mb4 cannot give
// back may also carry the original bytes and the character set (B-233). They
// are an extra: raw stays what was read as utf8mb4, and Bytes and Literal do
// not look at them.
type Value struct {
	typeName string
	raw      []byte
	null     bool
	// orig is set only by NewValueWithOriginal, and is never nil then (an empty
	// original is an empty, non-nil slice). lost is set only by
	// NewValueWithLostOriginal. origCharset is set with either.
	orig        []byte
	lost        bool
	origCharset string
}

// NewValue returns a Value holding a copy of raw, because database/sql reuses
// the buffer behind sql.RawBytes on the next Scan. A non-NULL value keeps
// raw != nil so an empty string stays distinct from NULL.
func NewValue(typeName string, raw []byte, isNull bool) Value {
	if isNull {
		return Value{typeName: typeName, null: true}
	}
	return Value{typeName: typeName, raw: append([]byte{}, raw...)}
}

// NewValueWithOriginal is NewValue for a non-NULL cell that also has its bytes
// in the column's own character set, because utf8mb4 cannot give them back
// (B-233). raw is what the server converted to utf8mb4 (a "?" for a code the
// character set does not assign); original is the cell as the character set
// stores it. Both are copied.
func NewValueWithOriginal(typeName string, raw []byte, charset string, original []byte) Value {
	v := NewValue(typeName, raw, false)
	v.orig = append([]byte{}, original...)
	v.origCharset = charset
	return v
}

// NewValueWithLostOriginal is NewValueWithOriginal for a cell whose original
// bytes the server could not give (B-278). raw is not what the column holds, so
// a writer must not take it for that without saying so.
func NewValueWithLostOriginal(typeName string, raw []byte, charset string) Value {
	v := NewValue(typeName, raw, false)
	v.lost = true
	v.origCharset = charset
	return v
}

// LostOriginal returns the name of the character set of a cell whose original
// bytes were needed and could not be read, and false for any other cell.
func (v Value) LostOriginal() (charset string, ok bool) {
	if !v.lost {
		return "", false
	}
	return v.origCharset, true
}

// Original returns the cell's bytes in the character set of its column and the
// name of that character set, and false for a cell that has no such extra (it
// reads back as utf8mb4 without loss, it is NULL, or see LostOriginal). The
// caller must not modify the bytes.
func (v Value) Original() (original []byte, charset string, ok bool) {
	if v.orig == nil {
		return nil, "", false
	}
	return v.orig, v.origCharset, true
}

// Type returns database/sql's DatabaseTypeName of the column.
func (v Value) Type() string { return v.typeName }

// IsNull reports whether the cell is NULL.
func (v Value) IsNull() bool { return v.null }

// Bytes returns the cell as the server formatted it, or nil for NULL. The
// caller must not modify it.
func (v Value) Bytes() []byte { return v.raw }

// Literal formats v as a MySQL SQL literal.
func (v Value) Literal() string { return Literal(v.typeName, v.raw, v.null) }

// OutputLiteral formats v as the literal a MySQL dump writes. A cell that kept
// its original bytes (B-233) is written as a hex literal with its character
// set, such as _cp932 X'8540', so the restore gives the bytes back instead of
// the "?" the server converted them to (B-234). Any other cell is Literal.
func (v Value) OutputLiteral() string {
	if v.null || len(v.orig) == 0 {
		return v.Literal()
	}
	return "_" + v.origCharset + " X'" + hexBody(v.orig) + "'"
}

// Literals formats each value of row as the literal a MySQL dump writes
// (OutputLiteral).
func Literals(row []Value) []string {
	out := make([]string, len(row))
	for i, v := range row {
		out[i] = v.OutputLiteral()
	}
	return out
}

const hexDigits = "0123456789ABCDEF"

// QuoteIdent quotes a MySQL identifier, doubling embedded backticks.
func QuoteIdent(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "``") + "`"
}

// Literal formats raw (as returned by the MySQL text protocol) as a SQL literal.
func Literal(typeName string, raw []byte, isNull bool) string {
	if isNull {
		return "NULL"
	}
	t := strings.ToUpper(strings.TrimSpace(typeName))
	t = strings.TrimPrefix(t, "UNSIGNED ")
	switch t {
	case "FLOAT", "DOUBLE":
		// A bare "-0" is the integer 0 negated and "-0.0" a decimal, so both
		// lose the sign; an exponent makes a float literal (B-059).
		if isNegativeZero(raw) {
			return "-0e0"
		}
		return string(raw)
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "INTEGER", "BIGINT",
		"DECIMAL", "NUMERIC", "YEAR":
		return string(raw)
	case "BIT":
		return bitLiteral(raw)
	case "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY", "GEOMETRY", "VECTOR":
		// MySQL 9 refuses a string literal for VECTOR (ERROR 6136), so the
		// bytes are written as hex (B-242).
		return hexLiteral(raw)
	}
	return quote(raw)
}

func bitLiteral(raw []byte) string {
	bits := new(big.Int).SetBytes(raw).Text(2)
	return "b'" + bits + "'"
}

func hexLiteral(raw []byte) string {
	if len(raw) == 0 {
		return "''"
	}
	return "0x" + hexBody(raw)
}

// hexBody returns raw as uppercase hex digits.
func hexBody(raw []byte) string {
	var b strings.Builder
	b.Grow(2 * len(raw))
	for _, c := range raw {
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&0x0f])
	}
	return b.String()
}

// quote escapes raw like mysql_real_escape_string, byte by byte.
func quote(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw) + 2)
	b.WriteByte('\'')
	for _, c := range raw {
		switch c {
		case 0:
			b.WriteString(`\0`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '"':
			b.WriteString(`\"`)
		case 0x1a:
			b.WriteString(`\Z`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}
