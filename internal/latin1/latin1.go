// Package latin1 reads and checks the specs of --latin1-as (design 14.9.4,
// B-260; its first form --latin1-as-utf8 is design 14.3, B-125): the columns
// declared latin1 whose bytes hold text in an encoding. It only decides which
// columns a run names and how their bytes decode; how they are written is not
// here.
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

// Spec is one --latin1-as value, SPEC=ENC, where SPEC is DB.TABLE.COLUMN with
// a part that may be Wildcard. A value of --latin1-as-utf8 has no =ENC and
// Encoding UTF8 (see ParseUTF8Specs).
type Spec struct {
	// Text is the spec as it was written, for messages.
	Text              string
	DB, Table, Column string
	Encoding          Encoding
}

// Column is a column that a run reads as text, spelled as the catalog spells it.
type Column struct {
	DB, Table, Column string
}

// Resolved is a column that a run reads as text and the encoding its bytes are
// in, as Resolve gives it.
type Resolved struct {
	Column
	Encoding Encoding
}

func compareColumns(a, b Column) int {
	return cmp.Or(cmp.Compare(a.DB, b.DB), cmp.Compare(a.Table, b.Table), cmp.Compare(a.Column, b.Column))
}

// ParseSpecs splits the values of --latin1-as, each SPEC=ENC. The encoding is
// what follows the last = (utf8, cp932 or eucjp), so a part of the spec may
// hold one; an empty spec or no = is an error. The spec is split as with
// --exclude-table: the database is the part before the first dot and the column
// the part after the last, and the table is what lies between them. A table or
// a column whose name has a dot in the wrong place cannot be written; that is a
// limit of this version. Every bad spec is reported, together.
func ParseSpecs(specs []string) ([]Spec, error) {
	var out []Spec
	var errs []error
	for _, s := range specs {
		i := strings.LastIndexByte(s, '=')
		if i < 0 {
			errs = append(errs, fmt.Errorf("%q is not of the form DB.TABLE.COLUMN=ENC (ENC is utf8, cp932 or eucjp)", s))
			continue
		}
		enc, err := ParseEncoding(s[i+1:])
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", s, err))
			continue
		}
		k, err := mask.SplitKey(s[:i])
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", s, err))
			continue
		}
		out = append(out, Spec{Text: s, DB: k.DB, Table: k.Table, Column: k.Column, Encoding: enc})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// ParseUTF8Specs splits the values of --latin1-as-utf8, each a bare
// DB.TABLE.COLUMN as before B-260; each becomes a spec with Encoding UTF8. The
// split and the errors are those of ParseSpecs's spec part.
func ParseUTF8Specs(specs []string) ([]Spec, error) {
	var out []Spec
	var errs []error
	for _, s := range specs {
		k, err := mask.SplitKey(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, Spec{Text: s, DB: k.DB, Table: k.Table, Column: k.Column, Encoding: UTF8})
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
// name with their encoding, each once, in the order of database, table and
// column name (so it does not depend on the order of the specs). Only a column
// of a table whose rows are output counts: a view, a table left out, a table
// dumped without data and a generated column are not there to be read. A spec
// that names one column must name a latin1 column; a spec with a wildcard means
// "the latin1 columns that match", so it skips the others. A spec that matches
// nothing, and a wildcard that finds no latin1 column, are errors, as are the
// specs that name a column that is not latin1. A column named with two
// different encodings, even across overlapping specs, is an error too.
// Every bad spec is reported, together.
func Resolve(specs []Spec, cat mask.Catalog) ([]Resolved, error) {
	type named struct {
		enc  Encoding
		text string
	}
	seen := map[Column]named{}
	var errs []error
	for _, s := range specs {
		cols, err := resolveOne(s, cat)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", s.Text, err))
			continue
		}
		for _, c := range cols {
			if p, ok := seen[c]; ok {
				if p.enc != s.Encoding {
					errs = append(errs, fmt.Errorf("column %s is named by %q (encoding %s) and %q (encoding %s): the same column with different encodings",
						c, p.text, p.enc, s.Text, s.Encoding))
				}
				continue
			}
			seen[c] = named{enc: s.Encoding, text: s.Text}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if len(seen) == 0 {
		return nil, nil
	}
	out := make([]Resolved, 0, len(seen))
	for c, n := range seen {
		out = append(out, Resolved{Column: c, Encoding: n.enc})
	}
	slices.SortFunc(out, func(a, b Resolved) int { return compareColumns(a.Column, b.Column) })
	return out, nil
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
					other = fmt.Sprintf("column %s.%s.%s is not latin1 (its character set is %s), so it cannot hold text declared as latin1",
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
