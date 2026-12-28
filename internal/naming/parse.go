package naming

import "strings"

// Kind is the kind of a file of the dump of one database.
type Kind string

// The kinds of files, one per name form of this package.
const (
	KindSchema      Kind = "schema"
	KindData        Kind = "data"
	KindRoutines    Kind = "routines"
	KindViews       Kind = "views"
	KindTriggers    Kind = "triggers"
	KindEvents      Kind = "events"
	KindConstraints Kind = "constraints"
	KindD1          Kind = "d1"
	// KindSchemaJSON and KindDataJSONL are the files of --format jsonl (B-256):
	// <db>.00-schema.json and <db>.10-data.<table>[.NNNN].jsonl.
	KindSchemaJSON Kind = "schema-json"
	KindDataJSONL  Kind = "data-jsonl"
)

// ParsedFile is a file name taken apart.
type ParsedFile struct {
	// DB is the database part of the name, as the file spells it (escaped, and
	// possibly shortened).
	DB string
	// Kind is the kind of the file.
	Kind Kind
	// Table is the table part of a data file name, as the file spells it
	// (escaped, and possibly shortened). It is empty for the other kinds.
	Table string
	// Part is the part number of a data file written as several files, counted
	// from 1; 0 for a single file and for the other kinds.
	Part int
}

var fixedSuffixes = []struct {
	suffix string
	kind   Kind
}{
	{schemaSuffix, KindSchema},
	{jsonSchemaSuffix, KindSchemaJSON},
	{routinesSuffix, KindRoutines},
	{viewsSuffix, KindViews},
	{triggersSuffix, KindTriggers},
	{eventsSuffix, KindEvents},
	{constraintsSuffix, KindConstraints},
	{d1Suffix, KindD1},
}

// ParseFile takes a file name of a dump apart: the inverse of the file name
// functions of this package (and of Plan). The database, table and part number
// can be told apart without knowing the original names, because an escaped name
// (shortened or not) never contains '.': the database part ends at the first
// '.', and for a data file the table part ends at the next '.'. A part number
// follows the table part and has at least minPartDigits digits.
//
// ok is false for a name that has none of these forms. A name of a compressed
// file has ".gz" after the forms of this package, so a caller that reads it
// takes that extension off first (see naming.IsCompressed). ParseFile does not
// check which database the file belongs to (see Plan.IsOwned).
func ParseFile(file string) (p ParsedFile, ok bool) {
	dot := strings.IndexByte(file, '.')
	if dot <= 0 {
		return ParsedFile{}, false
	}
	db, rest := file[:dot], file[dot:]
	for _, s := range fixedSuffixes {
		if rest == s.suffix {
			return ParsedFile{DB: db, Kind: s.kind}, true
		}
	}
	// The infix and the extension must not overlap: "x.10-data.sql" has both,
	// sharing the last '.', and no table part.
	if p, ok := parseDataName(db, rest, sqlExt, KindData); ok {
		return p, true
	}
	return parseDataName(db, rest, jsonlExt, KindDataJSONL)
}

// parseDataName reads the name of a data file with extension ext and kind:
// the data infix, the escaped table part, an optional part number and ext.
func parseDataName(db, rest, ext string, kind Kind) (ParsedFile, bool) {
	if len(rest) < len(dataInfix)+len(ext) || !strings.HasPrefix(rest, dataInfix) || !strings.HasSuffix(rest, ext) {
		return ParsedFile{}, false
	}
	body := rest[len(dataInfix) : len(rest)-len(ext)]
	if body == "" {
		return ParsedFile{}, false
	}
	table, num, split := strings.Cut(body, ".")
	if table == "" {
		return ParsedFile{}, false
	}
	p := ParsedFile{DB: db, Kind: kind, Table: table}
	if !split {
		return p, true
	}
	part, ok := parsePartNumber(num)
	if !ok {
		return ParsedFile{}, false
	}
	p.Part = part
	return p, true
}

// maxPartDigits is the most digits of a part number ParseFile accepts, so the
// number always fits an int. A split table has far fewer parts than this.
const maxPartDigits = 9

// parsePartNumber parses the part number of a data file name the way
// dataFileParts writes it: only digits, at least minPartDigits of them, and at
// least 1. The width is that of the number of parts of the table, not of this
// number (part 1 of 12000 is "00001"), so leading zeros are not checked.
func parsePartNumber(s string) (int, bool) {
	if len(s) < minPartDigits || len(s) > maxPartDigits {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, n >= 1
}
