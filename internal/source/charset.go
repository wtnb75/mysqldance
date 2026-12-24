package source

import (
	"strings"

	"mysqldance/internal/sqlvalue"
)

// unassignedCodeCharsets are the character sets that have codes utf8mb4 cannot
// give back, so a value in one of them may read as "?" (or U+FFFD, or NULL) and
// lose its bytes (B-118, B-233). The list is fixed: it was found by converting
// every 1-, 2- and 3-byte code of each character set of MySQL 8.4 (and the
// 4-byte codes of gb18030) to utf8mb4 and back, and keeping the ones where some
// code did not return as itself. The result and the method are in section 11 of
// the design document. A character set that is not here (latin1, the utf8 family,
// binary and so on) came back clean on MySQL 8.4, so its columns are read as they
// were. The list was derived on MySQL 8.4 only; the query it adds was run on 8.0,
// MariaDB 10.11 and 11.4, and MySQL 5.7 and 5.6 (the same section), but their own
// tables of codes were not compared, so a character set that has holes only on
// one of them is not here.
var unassignedCodeCharsets = map[string]bool{
	"armscii8": true, "big5": true, "cp1250": true, "cp1251": true, "cp1256": true,
	"cp1257": true, "cp932": true, "dec8": true, "eucjpms": true, "euckr": true,
	"gb18030": true, "gb2312": true, "gbk": true, "geostd8": true, "greek": true,
	"hebrew": true, "hp8": true, "sjis": true, "swe7": true, "tis620": true,
	"ucs2": true, "ujis": true,
}

// hasUnassignedCodes reports whether a column of the character set may hold a
// value that utf8mb4 cannot give back. The name is as information_schema gives it.
func hasUnassignedCodes(charset string) bool {
	return unassignedCodeCharsets[strings.ToLower(charset)]
}

// lossCheckSelect returns the select item that says whether the value of c, a
// column whose character set has unassigned codes, does not survive the trip to
// utf8mb4 and back: 1 if so, 0 if it does or if the value is NULL. It is an item
// of its own because HEX (rawCheckSelect) is also NULL when its result is larger
// than the server's max_allowed_packet (MariaDB, B-278).
func lossCheckSelect(c sqlvalue.Column) string {
	return "CASE WHEN " + sqlvalue.QuoteIdent(c.Name) + " IS NULL OR " + roundTrips(c) + " THEN 0 ELSE 1 END"
}

// rawCheckSelect returns the select item that reads the original bytes of c when
// its value does not survive the trip (see lossCheckSelect), and NULL when it
// does, when the value is NULL, or when the server cannot give the HEX.
func rawCheckSelect(c sqlvalue.Column) string {
	return "CASE WHEN " + roundTrips(c) + " THEN NULL ELSE HEX(CAST(" + sqlvalue.QuoteIdent(c.Name) + " AS BINARY)) END"
}

// roundTrips is the condition that the value of c comes back from utf8mb4 as it
// was. The comparison uses the _bin collation: it pads with spaces, but the
// trip never changes only the trailing spaces, so it hides no loss (R-270). A
// conversion that gives NULL (a code the character set cannot convert at all)
// does not equal the value either. The character set name is one of the fixed
// list, not user input.
func roundTrips(c sqlvalue.Column) string {
	q := sqlvalue.QuoteIdent(c.Name)
	cs := strings.ToLower(c.CharacterSet)
	return "CONVERT(CONVERT(" + q + " USING utf8mb4) USING " + cs + ") COLLATE " + cs + "_bin = " +
		q + " COLLATE " + cs + "_bin"
}
