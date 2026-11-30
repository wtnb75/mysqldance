// Package latin1 reads and checks the specs of --latin1-as-utf8 (design 14.3):
// the columns declared latin1 whose bytes are really UTF-8. It only decides
// which columns a run names; how their values are read and written is not here.
package latin1

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mysqldance/internal/mask"
)

// Wildcard stands for any value in one part of a spec. A part is either this
// or an exact name; "a*" is the name a*, not a pattern.
const Wildcard = "*"

// Spec is one --latin1-as-utf8 value, DB.TABLE.COLUMN, with a part that may be
// Wildcard.
type Spec struct {
	// Text is the spec as it was written, for messages.
	Text              string
	DB, Table, Column string
}

// Column is a column that a run reads as UTF-8, spelled as the catalog spells it.
type Column struct {
	DB, Table, Column string
}

// ParseSpecs splits the specs. The split is that of mask.SplitKey, so the same
// as --exclude-table: the database is the part before the first dot and the
// column the part after the last, and the table is what lies between them. A
// table or a column whose name has a dot in the wrong place cannot be written;
// that is a limit of this version. Every bad spec is reported, together.
func ParseSpecs(specs []string) ([]Spec, error) {
	var out []Spec
	var errs []error
	for _, s := range specs {
		k, err := mask.SplitKey(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, Spec{Text: s, DB: k.DB, Table: k.Table, Column: k.Column})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

func (s Spec) hasWildcard() bool {
	return s.DB == Wildcard || s.Table == Wildcard || s.Column == Wildcard
}

// Resolve matches the specs against the catalog and returns the columns they
// name, each once, in the order of database, table and column name (so it does
// not depend on the order of the specs). Only a column of a table whose rows are
// output counts: a view, a table left out, a table dumped without data and a
// generated column are not there to be read. A spec that names one column must
// name a latin1 column; a spec with a wildcard means "the latin1 columns that
// match", so it skips the others. A spec that matches nothing, and a wildcard
// that finds no latin1 column, are errors, as are the specs that name a column
// that is not latin1. Every bad spec is reported, together.
func Resolve(specs []Spec, cat mask.Catalog) ([]Column, error) {
	var out []Column
	var errs []error
	for _, s := range specs {
		cols, err := resolveOne(s, cat)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", s.Text, err))
			continue
		}
		out = append(out, cols...)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Column) int {
		return cmp.Or(cmp.Compare(a.DB, b.DB), cmp.Compare(a.Table, b.Table), cmp.Compare(a.Column, b.Column))
	})
	return slices.Compact(out), nil
}

// sameName compares a name of the spec with the catalog's: a table or database
// follows the server's rule for the case of names, a column never does.
func sameName(spec, name string, fold bool) bool {
	if spec == Wildcard {
		return true
	}
	if fold {
		return strings.EqualFold(spec, name)
	}
	return spec == name
}

func resolveOne(s Spec, cat mask.Catalog) ([]Column, error) {
	var found []Column
	// The first column that matches but is not latin1, for the message.
	var other string
	others := 0
	// In the order of the names, so the column an error names does not depend on the map.
	for _, db := range slices.Sorted(maps.Keys(cat.Databases)) {
		if !sameName(s.DB, db, cat.FoldTableCase) {
			continue
		}
		for _, tbl := range cat.Databases[db] {
			if tbl.View || tbl.Excluded || tbl.NoData || !sameName(s.Table, tbl.Name, cat.FoldTableCase) {
				continue
			}
			for _, c := range tbl.Columns {
				if c.Generated || !sameName(s.Column, c.Name, true) {
					continue
				}
				if strings.EqualFold(c.CharacterSet, "latin1") {
					found = append(found, Column{DB: db, Table: tbl.Name, Column: c.Name})
					continue
				}
				if others == 0 {
					charset := cmp.Or(c.CharacterSet, "none")
					other = fmt.Sprintf("column %s.%s.%s is not latin1 (its character set is %s), so it cannot hold UTF-8 declared as latin1",
						db, tbl.Name, c.Name, charset)
				}
				others++
			}
		}
	}
	switch {
	case len(found)+others == 0:
		return nil, errors.New("matches no column that is output (a column of a table dumped with its rows, not a generated one)")
	case !s.hasWildcard() && others > 0:
		return nil, errors.New(other)
	case len(found) == 0:
		// An error on purpose, not a warning: design 14.3 does not let a spec that
		// finds nothing pass silently (review ledger R-272).
		return nil, errors.New("matches no latin1 column")
	}
	return found, nil
}
