package source

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// appendSortKey appends the sort key of a row of a table without a key to dst:
// the MySQL literals of its cells joined with commas. Rows are ordered by this
// text in byte order, which does not depend on collations or the server.
// Rendering each cell to a string here and again in the writer is accepted
// (review ledger R-045).
//
// A cell that has original bytes (B-233) adds them after the literals, as 0x00,
// the column's position, the length and the bytes. A literal never holds a 0x00 (it writes
// NUL as \0), so this cannot change the order of rows that differ in their
// literals. It makes two rows that read the same text but hold other bytes sort
// apart: extsort needs equal keys to mean equal records.
//
// A cell whose original bytes are lost (B-278) adds the same with the length 0
// and no bytes: an empty value always makes the trip, so it has no original.
func appendSortKey(dst []byte, row []sqlvalue.Value) []byte {
	for i, v := range row {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, v.Literal()...)
	}
	for i, v := range row {
		if orig, _, ok := v.Original(); ok {
			dst = append(dst, 0)
			dst = binary.AppendUvarint(dst, uint64(i))
			// The length makes it self-delimiting: the bytes may hold a 0x00 too.
			dst = binary.AppendUvarint(dst, uint64(len(orig)))
			// The length makes it self-delimiting: the bytes may hold a 0x00 too.
			dst = append(dst, orig...)
		} else if _, lost := v.LostOriginal(); lost {
			dst = append(dst, 0)
			dst = binary.AppendUvarint(dst, uint64(i))
			dst = binary.AppendUvarint(dst, 0)
		}
	}
	return dst
}

// appendOrderKey appends the sort key of a row of a table whose key the mask
// changed (B-171): the key columns in order, each encoded so that comparing the
// bytes of two keys gives the order the server gives the same rows by the key
// (see orderByClause). A string is its bytes, with 0x00 written as 0x00 0xFF and
// the end as 0x00 0x00, so that a string that starts another comes first and no
// column runs into the next. An integer is 8 bytes, big-endian, of the number
// (a signed one with its sign bit flipped, so a negative number comes first;
// an unsigned one as it is, so a value above 2^63 fits). A NULL, or an integer
// the text of which is not one, is an error naming the column and never the value.
func appendOrderKey(dst []byte, parts []mask.KeyPart, row []sqlvalue.Value) ([]byte, error) {
	for _, p := range parts {
		if p.Position < 0 || p.Position >= len(row) {
			return nil, fmt.Errorf("key column %s is not in the row", sqlvalue.QuoteIdent(p.Column))
		}
		v := row[p.Position]
		if v.IsNull() {
			return nil, fmt.Errorf("key column %s is NULL after the mask, so the rows cannot be sorted by it", sqlvalue.QuoteIdent(p.Column))
		}
		switch p.Kind {
		case mask.KeyString:
			for _, b := range v.Bytes() {
				dst = append(dst, b)
				if b == 0 {
					dst = append(dst, 0xFF)
				}
			}
			dst = append(dst, 0, 0)
		case mask.KeyInt:
			var n uint64
			var err error
			if p.Unsigned {
				n, err = strconv.ParseUint(string(v.Bytes()), 10, 64)
			} else {
				var s int64
				s, err = strconv.ParseInt(string(v.Bytes()), 10, 64)
				n = uint64(s) ^ 1<<63
			}
			if err != nil {
				return nil, fmt.Errorf("key column %s does not hold an integer after the mask", sqlvalue.QuoteIdent(p.Column))
			}
			dst = binary.BigEndian.AppendUint64(dst, n)
		default:
			return nil, fmt.Errorf("key column %s has a type the rows cannot be sorted by", sqlvalue.QuoteIdent(p.Column))
		}
	}
	return dst, nil
}

// encodeRow appends row to dst: per cell, 0 for NULL, else the length plus one
// and the bytes. A cell that is not NULL in a column whose character set has
// unassigned codes (hasUnassignedCodes) is followed by its original bytes in the
// form (B-233): 0 for none, 1 for lost ones (B-278), else the length plus two and
// the bytes. The types and the character sets are not stored; decodeRow takes them from the
// columns, which must be the ones of the row.
func encodeRow(dst []byte, cols []sqlvalue.Column, row []sqlvalue.Value) []byte {
	for i, v := range row {
		if v.IsNull() {
			dst = binary.AppendUvarint(dst, 0)
			continue
		}
		b := v.Bytes()
		dst = binary.AppendUvarint(dst, uint64(len(b))+1)
		dst = append(dst, b...)
		if hasUnassignedCodes(cols[i].CharacterSet) {
			if orig, _, ok := v.Original(); ok {
				dst = binary.AppendUvarint(dst, uint64(len(orig))+2)
				dst = append(dst, orig...)
			} else if _, lost := v.LostOriginal(); lost {
				dst = binary.AppendUvarint(dst, 1)
			} else {
				dst = binary.AppendUvarint(dst, 0)
			}
		}
	}
	return dst
}

var errBadRow = errors.New("corrupt sorted row")

// decodeRow reads a row written by encodeRow for cols. NewValue copies the bytes, so the
// values do not share memory with b.
func decodeRow(cols []sqlvalue.Column, b []byte) ([]sqlvalue.Value, error) {
	row := make([]sqlvalue.Value, len(cols))
	for i, c := range cols {
		n, w := binary.Uvarint(b)
		if w <= 0 {
			return nil, errBadRow
		}
		b = b[w:]
		if n == 0 {
			row[i] = sqlvalue.NewValue(c.TypeName, nil, true)
			continue
		}
		n--
		if n > uint64(len(b)) {
			return nil, errBadRow
		}
		val := b[:n]
		b = b[n:]
		if !hasUnassignedCodes(c.CharacterSet) {
			row[i] = sqlvalue.NewValue(c.TypeName, val, false)
			continue
		}
		m, w := binary.Uvarint(b)
		if w <= 0 {
			return nil, errBadRow
		}
		b = b[w:]
		if m == 0 {
			row[i] = sqlvalue.NewValue(c.TypeName, val, false)
			continue
		}
		if m == 1 {
			row[i] = sqlvalue.NewValueWithLostOriginal(c.TypeName, val, c.CharacterSet)
			continue
		}
		m -= 2
		if m > uint64(len(b)) {
			return nil, errBadRow
		}
		row[i] = sqlvalue.NewValueWithOriginal(c.TypeName, val, c.CharacterSet, b[:m])
		b = b[m:]
	}
	if len(b) != 0 {
		return nil, errBadRow
	}
	return row, nil
}
