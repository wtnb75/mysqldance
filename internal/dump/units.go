package dump

import (
	"cmp"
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
	// possibly shortened). Empty for kindUnparsed.
	DB string
	// Kind is the kind of the files of the unit.
	Kind naming.Kind
	// Table is the table part of the file names of a data unit, as the names
	// spell it (escaped, and possibly shortened). For kindUnparsed it is the
	// file name. Empty for the other kinds.
	Table string
	// Files are the names of the files of the unit in the output directory, in
	// the order of the stream: a single file of the table first, then its parts
	// by number.
	Files []string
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

// groupUnits sorts file names into units; see ownedUnits for the order.
func groupUnits(names []string) []fileUnit {
	// The database part is in the key: files that spell it differently (an
	// earlier run shortened it, or used the other escape) are not one stream.
	type key struct {
		db    string
		kind  naming.Kind
		table string
	}
	type part struct {
		name string
		num  int
	}
	groups := map[key][]part{}
	for _, name := range names {
		// A compressed file belongs to the same unit as the uncompressed
		// file of its name (B-263), so the summary compares their contents.
		if p, ok := naming.ParseFile(strings.TrimSuffix(name, ".gz")); ok {
			k := key{p.DB, p.Kind, p.Table}
			groups[k] = append(groups[k], part{name, p.Part})
		} else {
			groups[key{kind: kindUnparsed, table: name}] = []part{{name, 0}}
		}
	}
	units := make([]fileUnit, 0, len(groups))
	for k, parts := range groups {
		slices.SortFunc(parts, func(a, b part) int {
			return cmp.Or(cmp.Compare(a.num, b.num), cmp.Compare(a.name, b.name))
		})
		u := fileUnit{DB: k.db, Kind: k.kind, Table: k.table, Files: make([]string, len(parts))}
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
