package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// MaxFileNameBytes is the common file-name length limit of file systems.
const MaxFileNameBytes = 255

const (
	// shortMark separates the kept head of a shortened name from its hash.
	// EscapeName escapes '~', so no unshortened name contains it and a
	// shortened name never equals an unshortened one.
	shortMark = "~"
	// hashLen is the number of hex digits of the hash of a shortened name.
	hashLen = 16
	// minShortLen is the least length a name can be shortened to: one kept
	// byte, the mark and the hash.
	minShortLen = 1 + len(shortMark) + hashLen
	// dbShortLen is the length a long database name is shortened to. It leaves
	// 155 bytes for the rest of a data file name.
	dbShortLen = 100
)

// shorten cuts the escaped name esc to at most maxLen bytes: a head of the
// name (never ending inside a %XX) plus shortMark and a fixed-length hash of
// the whole name. A name that already fits is returned as it is, as is one
// that cannot be shortened to maxLen.
func shorten(esc string, maxLen int) string {
	if len(esc) <= maxLen || maxLen < minShortLen {
		return esc
	}
	keep := maxLen - len(shortMark) - hashLen
	// Do not cut a %XX in the middle.
	if esc[keep-1] == '%' {
		keep--
	} else if keep >= 2 && esc[keep-2] == '%' {
		keep -= 2
	}
	sum := sha256.Sum256([]byte(esc))
	return esc[:keep] + shortMark + hex.EncodeToString(sum[:])[:hashLen]
}

// Plan holds the file names of one database. A name that would be over
// MaxFileNameBytes is shortened, and only then. The database part is the same
// in every file of the database (so the files still sort together, schema
// first), and is decided by the database and its tables alone.
type Plan struct {
	db              string
	escape          func(string) string // EscapeName, or EscapeNameCaseSafe
	dbEsc           string              // escape(db)
	dbComp          string              // the database part used in file names
	ownedComps      []string            // every form of the database part IsOwned accepts
	gz              string              // gzExt for a gzip run, else empty
	jsonl           bool                // the JSON Lines names of --format jsonl
	otherSchemaFile string              // the schema file name of the other format (B-299)
}

// NewPlan returns the plan for db with the given tables. The database part is
// shortened when some file of the database is over the limit and the database
// part of that file is not shorter than its table part.
func NewPlan(db string, tables []string) *Plan {
	return NewPlanCaseSafe(db, tables, false)
}

// NewPlanCaseSafe is NewPlan; with caseSafe the names are escaped with
// EscapeNameCaseSafe.
func NewPlanCaseSafe(db string, tables []string, caseSafe bool) *Plan {
	return NewPlanWith(db, tables, PlanOptions{CaseSafe: caseSafe})
}

// PlanOptions are the settings of a run that change its file names.
type PlanOptions struct {
	// CaseSafe escapes the names with EscapeNameCaseSafe.
	CaseSafe bool
	// Gzip adds ".gz" to every file name. The extension counts toward
	// MaxFileNameBytes, so a long name can be shortened further than without it.
	Gzip bool
	// JSONL names the files of --format jsonl (B-256): the schema file is
	// <db>.00-schema.json and the data files are <db>.10-data.<table>.jsonl.
	JSONL bool
}

// NewPlanWith is NewPlan with options.
func NewPlanWith(db string, tables []string, opt PlanOptions) *Plan {
	p := newPlanWithFormat(db, tables, opt, opt.JSONL)
	p.otherSchemaFile = newPlanWithFormat(db, tables, opt, !opt.JSONL).SchemaFile()
	return p
}

// newPlanWithFormat builds a Plan for the names of the format jsonl, with the
// other options in opt.
func newPlanWithFormat(db string, tables []string, opt PlanOptions, jsonl bool) *Plan {
	esc := EscapeName
	if opt.CaseSafe {
		esc = EscapeNameCaseSafe
	}
	p := &Plan{db: db, escape: esc, dbEsc: esc(db), ownedComps: ownedComps(db), jsonl: jsonl}
	if opt.Gzip {
		p.gz = gzExt
	}
	ext := len(p.dataExtOf()) + len(p.gz)
	p.dbComp = p.dbEsc
	fixed := constraintsSuffix
	if p.jsonl {
		fixed = jsonSchemaSuffix
	}
	over := len(p.dbEsc)+len(fixed)+len(p.gz) > MaxFileNameBytes
	for _, t := range tables {
		et := esc(t)
		if len(p.dbEsc)+len(dataInfix)+len(et)+ext <= MaxFileNameBytes {
			continue
		}
		// The table part is shortened instead, unless it is the shorter one or
		// there is too little room left to shorten it into.
		room := MaxFileNameBytes - len(p.dbEsc) - len(dataInfix) - ext
		if len(p.dbEsc) >= len(et) || room < minShortLen {
			over = true
		}
	}
	if over {
		p.dbComp = shorten(p.dbEsc, dbShortLen)
	}
	return p
}

// schemaSuffixOf returns the suffix of the schema file of the format.
func (p *Plan) schemaSuffixOf() string {
	if p.jsonl {
		return jsonSchemaSuffix
	}
	return schemaSuffix
}

// dataExtOf returns the extension of the data files of the format.
func (p *Plan) dataExtOf() string {
	if p.jsonl {
		return jsonlExt
	}
	return sqlExt
}

// DBShortened reports whether the database part of the file names is shortened.
func (p *Plan) DBShortened() bool { return p.dbComp != p.dbEsc }

// DBComponent returns the database part of the file names.
func (p *Plan) DBComponent() string { return p.dbComp }

// TableComponent returns the table part of the data file names of a table
// written as n files.
func (p *Plan) TableComponent(table string, n int) string {
	rest := len(p.dbComp) + len(dataInfix) + len(p.dataExtOf()) + len(p.gz) + partLen(n)
	return shorten(p.escape(table), MaxFileNameBytes-rest)
}

// TableShortened reports whether the table part of the data file names of a
// table written as n files is shortened.
func (p *Plan) TableShortened(table string, n int) bool {
	return p.TableComponent(table, n) != p.escape(table)
}

// EscapedDB returns the database name as the file names spell it before any
// shortening.
func (p *Plan) EscapedDB() string { return p.dbEsc }

// EscapedTable returns the table name as the file names spell it before any
// shortening.
func (p *Plan) EscapedTable(table string) string { return p.escape(table) }

// partLen is the length of the part number (with its dot) in the names of a
// table written as n files; 0 for a single file.
func partLen(n int) int {
	if n <= 1 {
		return 0
	}
	return 1 + max(minPartDigits, len(fmt.Sprint(n)))
}

// SchemaFile returns the schema file name of the database.
func (p *Plan) SchemaFile() string { return p.dbComp + p.schemaSuffixOf() + p.gz }

// OtherSchemaFile returns the schema file name of the other output format: the
// JSON Lines schema file for a SQL plan, and the SQL schema file for a JSON
// Lines plan, with the other options of the plan (B-299). An earlier dump of
// the other format is compared when --format was switched.
func (p *Plan) OtherSchemaFile() string { return p.otherSchemaFile }

// RoutinesFile returns the name of the file that holds the routines of the
// database (see RoutinesFile).
func (p *Plan) RoutinesFile() string { return p.dbComp + routinesSuffix + p.gz }

// ViewsFile returns the name of the file that holds the views of the database
// (see ViewsFile).
func (p *Plan) ViewsFile() string { return p.dbComp + viewsSuffix + p.gz }

// EventsFile returns the name of the file that holds the events of the
// database (see EventsFile).
func (p *Plan) EventsFile() string { return p.dbComp + eventsSuffix + p.gz }

// TriggersFile returns the name of the file that holds the triggers of the
// database (see TriggersFile).
func (p *Plan) TriggersFile() string { return p.dbComp + triggersSuffix + p.gz }

// ConstraintsFile returns the name of the constraints file of the database (see
// ConstraintsFile).
func (p *Plan) ConstraintsFile() string { return p.dbComp + constraintsSuffix + p.gz }

// SingleFile returns the name of a single output file of the database with the
// given suffix, dot included (e.g. ".d1.sql").
func (p *Plan) SingleFile(suffix string) string { return p.dbComp + suffix + p.gz }

// D1File returns the name of the single file of --target d1.
func (p *Plan) D1File() string { return p.SingleFile(d1Suffix) }

// DataFile returns the data file name of a table.
func (p *Plan) DataFile(table string) string { return p.DataFileParts(table, 1)[0] }

// DataFileParts returns the data file names of a table written as n files (see
// DataFileParts).
func (p *Plan) DataFileParts(table string, n int) []string {
	names := dataFileParts(p.dbComp, p.TableComponent(table, n), n, p.dataExtOf())
	for i := range names {
		names[i] += p.gz
	}
	return names
}

// IsCompressed reports whether file is named as a compressed file.
func IsCompressed(file string) bool { return strings.HasSuffix(file, gzExt) }

// IsOwned reports whether file is the schema file, the routines file, the
// views file, the triggers file, the events file, the constraints file or a
// data file of the database. Both the SQL names and the JSON Lines names
// (--format jsonl, B-256) count, whatever this run writes: after --format is
// switched, the files of the other format must not be left behind. Every form of
// the database part counts, whatever this run uses: shortened or not (that
// depends on the tables, so the files of an earlier dump may have the other
// form), and escaped with or without the case-safe escape (the option may have
// been switched). Such files must not be left behind. The forms of two databases
// never coincide: a literal upper-case letter only appears in the plain form,
// and %41..%5A only in the case-safe one. Each file counts with and without
// ".gz", whatever this run writes: after --compress is switched, the files of
// the other form must not be left behind.
func (p *Plan) IsOwned(file string) bool {
	for _, comp := range p.ownedComps {
		if isOwned(file, comp) {
			return true
		}
	}
	return false
}

// ownedComps lists every form of the database part IsOwned accepts.
func ownedComps(db string) []string {
	var comps []string
	for _, esc := range []string{EscapeName(db), EscapeNameCaseSafe(db)} {
		comps = append(comps, esc, shorten(esc, dbShortLen))
	}
	return comps
}

func isOwned(file, dbComp string) bool {
	// Only one ".gz" is taken off: "x.sql.gz.gz" is not a name of this tool.
	file = strings.TrimSuffix(file, gzExt)
	if file == dbComp+schemaSuffix || file == dbComp+jsonSchemaSuffix || file == dbComp+routinesSuffix || file == dbComp+viewsSuffix || file == dbComp+triggersSuffix || file == dbComp+eventsSuffix || file == dbComp+constraintsSuffix || file == dbComp+d1Suffix {
		return true
	}
	// The SQL and the JSON Lines data files both count, whatever the current
	// --format writes: switching it must not leave the other form behind.
	return strings.HasPrefix(file, dbComp+dataInfix) && (strings.HasSuffix(file, sqlExt) || strings.HasSuffix(file, jsonlExt))
}
