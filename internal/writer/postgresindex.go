package writer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// A btree index row of PostgreSQL (8 kB pages) takes at most pgMaxIndexRow
// bytes: a header, which grows when one of the values is NULL, and each value
// with its own header and alignment.
const (
	pgMaxIndexRow       = 2704
	pgIndexHeader       = 8
	pgIndexHeaderOfNull = 16
)

// pgPrefixIndex is how an index over a column prefix is created: the access
// method ("" for btree, else "USING hash "), the key list, and what the warning
// says it became.
type pgPrefixIndex struct {
	using, keys, became string
}

// postgresPrefixIndex converts a secondary index that has a prefix key part. A
// btree over a whole column would stop the restore on a long value, so a
// non-unique index keeps the whole columns only if their rows are certain to
// fit. Otherwise a single non-unique column becomes a hash index, and any other
// index one over expressions of the prefixes, if its rows are certain to fit.
// With cockroach, a non-unique index is always an ordinary index on the whole
// columns, since CockroachDB has no such btree size limit and rejects hash
// indexes (B-296). The error says why the index cannot be output. cols holds
// every column of ix by name.
func postgresPrefixIndex(ix source.IndexDef, cols map[string]source.ColumnDef, cockroach bool) (pgPrefixIndex, error) {
	if !ix.Unique {
		if cockroach {
			list := pgWholeColumnKeys(ix.Parts)
			return pgPrefixIndex{keys: list, became: "it is a btree on the whole of " + list + ", which CockroachDB accepts"}, nil
		}
		// Cloned: the parts are shared with the table definition.
		whole := slices.Clone(ix.Parts)
		for i := range whole {
			whole[i].Prefix = false
		}
		// An error only means that the whole columns cannot be indexed; the
		// conversions below apply then.
		if list, err := pgBtreeKeys(whole, cols); err == nil {
			return pgPrefixIndex{keys: list, became: "it is a btree on the whole of " + list + ", whose values always fit"}, nil
		}
		if len(ix.Parts) == 1 {
			// A hash index has no size limit, and no order either.
			return pgPrefixIndex{
				using:  "USING hash ",
				keys:   pgQuote(ix.Parts[0].Column),
				became: "it is a hash index on the whole column, which serves equality but not ranges or ORDER BY (CockroachDB rejects it)",
			}, nil
		}
	}
	list, err := pgBtreeKeys(ix.Parts, cols)
	if err != nil {
		return pgPrefixIndex{}, err
	}
	return pgPrefixIndex{keys: list, became: "it is created on " + list + ", which a query on the whole of a prefixed column cannot use for that column"}, nil
}

// postgresWholeIndex decides the shape of a non-unique index without a prefix
// key part (B-291). When its whole columns are certain to fit a btree row it
// returns changed false and the index is written as it is. Otherwise a single
// column becomes a hash index, several columns a btree on the longest leading
// columns that fit, and if even the first column does not fit, a hash index on
// that column. cols holds every column of ix by name.
func postgresWholeIndex(ix source.IndexDef, cols map[string]source.ColumnDef) (using, keys, became string, changed bool) {
	if list, err := pgBtreeKeys(ix.Parts, cols); err == nil {
		return "", list, "", false
	}
	for n := len(ix.Parts) - 1; n >= 1; n-- {
		if list, err := pgBtreeKeys(ix.Parts[:n], cols); err == nil {
			return "", list, "it is a btree on " + list + " only, so a query on the other columns cannot use it", true
		}
	}
	col := pgQuote(ix.Parts[0].Column)
	if len(ix.Parts) == 1 {
		return "USING hash ", col, "it is a hash index on the whole column, which serves equality but not ranges or ORDER BY (CockroachDB rejects it)", true
	}
	return "USING hash ", col, "it is a hash index on the first column only, which serves equality but not ranges or ORDER BY (CockroachDB rejects it)", true
}

// pgWholeFits reports whether the whole columns of ix are certain to fit a
// PostgreSQL btree row, the prefixes dropped as they are when the output keeps
// whole columns.
func pgWholeFits(ix source.IndexDef, cols map[string]source.ColumnDef) bool {
	whole := slices.Clone(ix.Parts)
	for i := range whole {
		whole[i].Prefix = false
	}
	_, err := pgBtreeKeys(whole, cols)
	return err == nil
}

// pgWholeColumnKeys renders the whole columns of parts, with DESC, for an index
// whose prefixes were dropped.
func pgWholeColumnKeys(parts []source.IndexPart) string {
	keys := make([]string, len(parts))
	for i, p := range parts {
		keys[i] = pgQuote(p.Column)
		if p.Desc {
			keys[i] += " DESC"
		}
	}
	return strings.Join(keys, ", ")
}

// pgBtreeKeys returns the key list of a btree index over parts, with an
// expression for each prefix part. The error says why the rows of that index are
// not certain to fit.
func pgBtreeKeys(parts []source.IndexPart, cols map[string]source.ColumnDef) (string, error) {
	keys := make([]string, len(parts))
	sum, smallestNullable := 0, 0
	for i, p := range parts {
		c := cols[p.Column]
		typ, _, err := pgColumnType(c)
		if err != nil {
			return "", err
		}
		keys[i] = pgQuote(p.Column)
		size, bounded := pgIndexValueSize(c, typ, p)
		if !bounded {
			return "", fmt.Errorf("column %s has no size limit", sqlvalue.QuoteIdent(p.Column))
		}
		if p.Prefix {
			if typ == "bytea" {
				keys[i] = "substring(" + keys[i] + " FROM 1 FOR " + strconv.Itoa(p.PrefixLen) + ")"
			} else {
				keys[i] = "left(" + keys[i] + ", " + strconv.Itoa(p.PrefixLen) + ")"
			}
		}
		if p.Desc {
			keys[i] += " DESC"
		}
		sum += size
		if c.Nullable && (smallestNullable == 0 || size < smallestNullable) {
			smallestNullable = size
		}
	}
	if pgIndexHeader+sum > pgMaxIndexRow ||
		smallestNullable > 0 && pgIndexHeaderOfNull+sum-smallestNullable > pgMaxIndexRow {
		return "", fmt.Errorf("its key can be longer than PostgreSQL's btree takes")
	}
	return strings.Join(keys, ", "), nil
}

// pgIndexValueSize returns the most bytes the key part p of column c (of the
// PostgreSQL type typ) takes in a btree index row, or false if it has no limit.
func pgIndexValueSize(c source.ColumnDef, typ string, p source.IndexPart) (int, bool) {
	// A variable-length value has a header of up to 4 bytes and is aligned to 4.
	variable := func(n int) (int, bool) { return (4 + n + 3) / 4 * 4, true }
	if p.Prefix {
		if typ == "bytea" {
			return variable(p.PrefixLen)
		}
		return variable(p.PrefixLen * utf8Width(c.CharacterSet))
	}
	// declared is the n of "varchar(n)" or "binary(n)".
	declared, _ := strconv.Atoi(pgPrecision(c.Type))
	switch c.DataType {
	case "char", "varchar":
		return variable(declared * utf8Width(c.CharacterSet))
	case "binary", "varbinary":
		return variable(declared)
	case "enum":
		// Counted in characters: information_schema may not show each one in its
		// own bytes.
		return variable(longestMember(c.Type) * utf8Width(c.CharacterSet))
	case "set":
		// A value can hold every member, and the type lists them all.
		return variable(len(c.Type))
	case "bit":
		return variable(4 + (declared+7)/8)
	}
	switch name, _, _ := strings.Cut(typ, "("); name {
	case "boolean", "smallint", "integer", "real", "date":
		return 4, true
	case "bigint", "double precision", "timestamp", "timestamptz":
		return 12, true // 8 bytes, after up to 4 of alignment
	case "interval":
		return 20, true
	case "numeric": // DECIMAL, and BIGINT UNSIGNED
		// Two bytes for every four digits, rounded up on both sides of the point.
		precision, _ := strconv.Atoi(parenPair.FindStringSubmatch(typ)[1])
		return variable(2 + 2*(precision/4+2))
	}
	return 0, false
}

// longestMember returns the most characters a member of the COLUMN_TYPE of an
// ENUM has, such as "enum('a','bc')". A quote in a member is doubled there and
// counts twice, which only raises the bound.
func longestMember(typ string) int {
	longest, n, inside := 0, 0, false
	r := []rune(typ)
	for i := 0; i < len(r); i++ {
		switch {
		case r[i] != '\'':
			if inside {
				n++
			}
		case inside && i+1 < len(r) && r[i+1] == '\'':
			n += 2
			i++
		default:
			inside = !inside
			longest, n = max(longest, n), 0
		}
	}
	return longest
}

// utf8Width is the most bytes one character of the MySQL character set takes in
// UTF-8, which is what PostgreSQL holds.
func utf8Width(charset string) int {
	switch charset {
	case "ascii":
		return 1
	case "armscii8", "big5", "cp1250", "cp1251", "cp1256", "cp1257", "cp850", "cp852", "cp866", "cp932",
		"dec8", "eucjpms", "euckr", "gb2312", "gbk", "geostd8", "greek", "hebrew", "hp8", "keybcs2",
		"koi8r", "koi8u", "latin1", "latin2", "latin5", "latin7", "macce", "macroman", "sjis", "swe7",
		"tis620", "ucs2", "ujis", "utf8", "utf8mb3":
		return 3
	}
	return 4
}
