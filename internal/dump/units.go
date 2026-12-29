package dump

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"mysqldance/internal/naming"
)

// kindUnparsed is the kind of a unit of one file that is owned by the dump but
// whose name has none of the forms of naming.ParseFile. Such a file is removed
// by removeStale like any other, so it must not drop out of the units.
const kindUnparsed naming.Kind = "unparsed"

// fileUnit is the unit the summary of the difference to an earlier dump is
// about (design 15.2): a file of the database, or all the files of one data
// table, which are compared as one stream whatever the number of its parts.
type fileUnit struct {
	// DB is the database part of the file names, as they spell it (escaped, and
	// possibly shortened), taken from the first file in stream order. Empty for
	// kindUnparsed.
	DB string
	// Kind is the kind of the files of the unit.
	Kind naming.Kind
	// Table is the table part of the file names of a data unit, as the names
	// spell it (escaped, and possibly shortened), taken from the first file in
	// stream order. For kindUnparsed it is the file name. Empty for the other
	// kinds.
	Table string
	// dbKey and tableKey identify the unit across spellings: see nameKey.
	dbKey, tableKey string
	// Files are the names of the files of the unit in the output directory, in
	// the order of the stream: a single file of the table first, then its parts
	// by number.
	Files []string
}

// shortHashLen is the number of hex digits naming puts after "~" in a
// shortened name.
const shortHashLen = 16

// nameKey is the key the summary groups a database or table part by (B-297):
// the first 16 hex digits of the SHA-256 of the whole escaped name. naming
// shortens a name to a head, "~" and those 16 hex digits, whatever the length
// it shortens to, and an unshortened escaped name never contains "~" (both
// escapes encode it). So the shortened and unshortened spellings of one name
// share a key, while two different names and the plain and case-safe spellings
// of one name do not.
func nameKey(part string) string {
	if i := strings.LastIndexByte(part, '~'); i >= 0 && isShortHash(part[i+1:]) {
		return part[i+1:]
	}
	sum := sha256.Sum256([]byte(part))
	return hex.EncodeToString(sum[:])[:shortHashLen]
}

// isShortHash reports whether s is a hash as naming writes it after "~": 16
// lower-case hex digits.
func isShortHash(s string) bool {
	if len(s) != shortHashLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}

// unitRank orders the kinds as the file names sort ("00" ... "90"). The files
// that no kind fits come last.
var unitRank = map[naming.Kind]int{
	naming.KindSchema:      0,
	naming.KindData:        1,
	naming.KindRoutines:    2,
	naming.KindViews:       3,
	naming.KindTriggers:    4,
	naming.KindEvents:      5,
	naming.KindConstraints: 6,
	naming.KindD1:          7,
	naming.KindSchemaJSON:  8,
	naming.KindDataJSONL:   9,
	kindUnparsed:           10,
}

// ownedUnits sorts the files of an earlier dump of the database of plan in dir
// into units. The files are those of ownedEntries, the ones removeStale
// removes or keeps, so a summary built from the units reports on the files the
// commit changes and on no others.
//
// The units are in the order of the kinds: the schema, the data, the routines,
// the views, the triggers, the events, the constraints, then the files of no
// kind. Within a kind they are in the order of their first file names. That
// is not always the order of the table names: '-' sorts before '.', so the
// file of table "t-x" comes before that of "t".
func ownedUnits(dir string, plan *naming.Plan) ([]fileUnit, error) {
	names, err := ownedEntries(dir, plan)
	if err != nil {
		return nil, err
	}
	return groupUnits(names), nil
}

// groupUnits sorts file names into units; see ownedUnits for the order. The
// database and table parts of the key are nameKey of the escaped names, so the
// shortened and unshortened spellings of one name are one unit (B-297); the
// plain and case-safe escapes stay apart, as do two different names. All the
// files of a unit are read, in stream order.
func groupUnits(names []string) []fileUnit {
	type key struct {
		db    string
		kind  naming.Kind
		table string
	}
	type part struct {
		name      string
		num       int
		db, table string // the spellings of this file
	}
	groups := map[key][]part{}
	for _, name := range names {
		// A compressed file belongs to the same unit as the uncompressed
		// file of its name (B-263), so the summary compares their contents.
		if p, ok := naming.ParseFile(strings.TrimSuffix(name, ".gz")); ok {
			k := key{nameKey(p.DB), p.Kind, nameKey(p.Table)}
			groups[k] = append(groups[k], part{name, p.Part, p.DB, p.Table})
		} else {
			k := key{kind: kindUnparsed, table: name}
			groups[k] = append(groups[k], part{name: name, table: name})
		}
	}
	units := make([]fileUnit, 0, len(groups))
	for k, parts := range groups {
		slices.SortFunc(parts, func(a, b part) int {
			return cmp.Or(cmp.Compare(a.num, b.num), cmp.Compare(a.name, b.name))
		})
		u := fileUnit{
			DB:       parts[0].db,
			Kind:     k.kind,
			Table:    parts[0].table,
			dbKey:    k.db,
			tableKey: k.table,
			Files:    make([]string, len(parts)),
		}
		for i, p := range parts {
			u.Files[i] = p.name
		}
		units = append(units, u)
	}
	slices.SortFunc(units, func(a, b fileUnit) int {
		return cmp.Or(
			cmp.Compare(unitRank[a.Kind], unitRank[b.Kind]),
			cmp.Compare(a.Files[0], b.Files[0]),
		)
	})
	return units
}
