package mask

import (
	"fmt"
	"strings"
	"sync/atomic"

	"mysqldance/internal/sqlvalue"
)

// plannedRule is a rule that was checked and prepared by Resolve.
type plannedRule struct {
	spec  string
	col   string
	index int
	fn    Func
	// use is the transform of the rule, for the usage report.
	use string
	// hits counts the rows whose value was not NULL when the transform was
	// called. It is nil for a rule with paths: those count in leaves.
	hits *atomic.Int64
	// leaves are the paths of a rule with paths, in the order of the file, that
	// change a value (a keep path is not here: it cannot miss).
	leaves []*pathLeaf
	// derived is true for a rule that makes its column from the column at position
	// from (B-187). Such a rule is applied after the others, and its hits are the
	// rows where that column is not NULL.
	derived bool
	from    int
	// fromCol is the name of that column, checked in Table like col.
	fromCol string
	// readsCol is the name of another column of the row whose value the
	// transform reads (shift_date's by, B-257), or "" when it reads none, and
	// reads is its position, checked in Table like from.
	readsCol string
	reads    int
	// ownHits is true for a rule whose transform reports its own hits (OwnHits).
	ownHits bool
}

// planTable is what a table of the plan keeps besides its rules: its name, and
// the count of the rows that passed through its transforms.
type planTable struct {
	db, table string
	rows      atomic.Int64
}

// Plan is what Resolve makes of the rules: for each table, the transforms to
// apply to its rows. It is read only once built (the counters of the usage
// excepted, which are atomic), so the tables of a dump can use it from several
// goroutines.
type Plan struct {
	tables map[string][]plannedRule
	// info is the table of each key of tables, and order the keys in the order
	// the first rule of each table was added, so the usage is reported the same
	// way every time.
	info  map[string]*planTable
	order []string
	// checked is, for each table, the columns a UniqueChecked transform was
	// planned for; Resolve turns it into the unique checks (see Uniques).
	checked map[string]*checkedTable
	uniques uniqueChecks
	// reorders are the tables whose ordering key a UniqueChecked transform
	// changes; their rows are sorted by the new key (see Reorder).
	reorders map[string]CatalogTable
	// keyed is set when a planned rule uses a key (a transform that needs the
	// salt).
	keyed bool
}

// UsesKey reports whether some rule of the plan uses the salt, so that a
// context (--mask-context) has an effect on the output.
func (p *Plan) UsesKey() bool { return p != nil && p.keyed }

func planKey(db, table string) string { return db + "\x00" + table }

// add records the rule for the column. db and the names are the catalog's
// spelling, the one Table is asked with. use is the transform's name. leaves
// are the paths of a rule with paths (nil for the other rules).
func (p *Plan) add(db, table string, col Column, spec, use string, fn Func, leaves []*pathLeaf) {
	key := planKey(db, table)
	if p.info == nil {
		p.info = map[string]*planTable{}
	}
	if p.info[key] == nil {
		p.info[key] = &planTable{db: db, table: table}
		p.order = append(p.order, key)
	}
	r := plannedRule{spec: spec, col: col.Name, index: col.Index, fn: fn, use: use, leaves: leaves}
	if leaves == nil {
		r.hits = new(atomic.Int64)
	}
	p.tables[key] = append(p.tables[key], r)
}

// markDerived marks the rule added last as one that reads the column at position
// from of the row (a derive rule, B-187): it is applied after the other rules, and
// counts a hit when that column is not NULL.
func (p *Plan) markDerived(db, table string, from Column) {
	rules := p.tables[planKey(db, table)]
	rules[len(rules)-1].derived = true
	rules[len(rules)-1].from = from.Index
	rules[len(rules)-1].fromCol = from.Name
}

// markOwnHits marks the rule added last as one whose transform counts its own
// hits (B-188).
func (p *Plan) markOwnHits(db, table string) {
	rules := p.tables[planKey(db, table)]
	rules[len(rules)-1].ownHits = true
}

// markReadsColumn marks the rule added last as one whose transform reads the
// value of the column from the row (B-257).
func (p *Plan) markReadsColumn(db, table string, col Column) {
	rules := p.tables[planKey(db, table)]
	rules[len(rules)-1].readsCol = col.Name
	rules[len(rules)-1].reads = col.Index
}

// RuleUsage is how many rows a rule was used on, for the report at the end of a
// dump. It holds names and counts, never a value.
type RuleUsage struct {
	DB, Table, Column string
	// Use is the name of the transform. Path is the JSON path of a rule with
	// paths ("" for a rule on the whole column).
	Use, Path string
	// Hits is the rows the rule was applied to: the rows whose value was
	// not NULL (a path: the rows where it found a value that is not a JSON null).
	// Rows is the rows of the table that were read.
	Hits, Rows int64
}

// Unused reports whether the rule did nothing on a table that has rows, which
// is what a misspelled path (or a column that is NULL in every row) looks like. A table with no rows is not
// a sign of a mistake.
func (u RuleUsage) Unused() bool { return u.Hits == 0 && u.Rows > 0 }

// Usage returns, for each rule that calls a transform, how many rows it was used
// on so far. keep and a rule that only marks a column quasi are not here: they
// cannot miss. The order is that of the tables as the rules first named them,
// then of the rules, so the same run gives the same report. It is meant for
// after the tables were read.
func (p *Plan) Usage() []RuleUsage {
	if p == nil {
		return nil
	}
	var out []RuleUsage
	for _, key := range p.order {
		info := p.info[key]
		rows := info.rows.Load()
		for _, r := range p.tables[key] {
			u := RuleUsage{DB: info.db, Table: info.table, Column: r.col, Use: r.use, Rows: rows}
			if r.hits != nil {
				u.Hits = r.hits.Load()
				out = append(out, u)
				continue
			}
			for _, l := range r.leaves {
				lu := u
				lu.Use, lu.Path, lu.Hits = l.use, l.path, l.hits.Load()
				out = append(out, lu)
			}
		}
	}
	return out
}

// Empty reports whether the plan has no rule for any table.
func (p *Plan) Empty() bool { return p == nil || len(p.tables) == 0 }

// Table returns the function that transforms a row of the table in place, or
// nil when no rule is for the table (so a table without a rule pays nothing per
// row). cols are the columns of the rows, as the dump reads them: the check
// that they are the columns the rules were prepared for makes a table that
// changed between the check and the read an error, never a rule applied to
// another column.
//
// Every transform sees the row as it was read, whatever the rules before it did
// to other columns, so the order of the rules in the file does not matter. The
// exception is a derive rule (B-187): it is applied after all the others, and sees
// the row with the values they wrote. An error names the column and the rule and
// never a value.
func (p *Plan) Table(db, table string, cols []sqlvalue.Column) (func(row []sqlvalue.Value) error, error) {
	if p == nil {
		return nil, nil
	}
	rules := p.tables[planKey(db, table)]
	if len(rules) == 0 {
		return nil, nil
	}
	for _, r := range rules {
		if r.index < 0 || r.index >= len(cols) || !strings.EqualFold(cols[r.index].Name, r.col) {
			return nil, fmt.Errorf("rule %s: column %q is not where it was when the rules were checked", r.spec, r.col)
		}
		if r.derived && (r.from < 0 || r.from >= len(cols) || !strings.EqualFold(cols[r.from].Name, r.fromCol)) {
			return nil, fmt.Errorf("rule %s: the column it is derived from is not where it was when the rules were checked", r.spec)
		}
		if r.readsCol != "" && (r.reads < 0 || r.reads >= len(cols) || !strings.EqualFold(cols[r.reads].Name, r.readsCol)) {
			return nil, fmt.Errorf("rule %s: the column it reads is not where it was when the rules were checked", r.spec)
		}
		if r.fn == nil {
			return nil, fmt.Errorf("rule %s: the transform has no implementation", r.spec)
		}
	}
	info := p.info[planKey(db, table)]
	if info == nil {
		return nil, fmt.Errorf("table %s.%s: the plan has rules for it but no counters", db, table)
	}
	apply := func(row []sqlvalue.Value, r plannedRule) (sqlvalue.Value, error) {
		// A NULL is not a hit on purpose (B-172: a column that is NULL in every row
		// is reported as unused), and no transform writes over a NULL.
		hit := r.index
		if r.derived {
			// A derive rule hits when the column it reads has a value to derive from
			// (the rows_hit of B-187, by decision: not the change of its own column;
			// see review ledger R-253).
			hit = r.from
		}
		if r.ownHits {
			// The transform says whether it changed the row (B-188).
			var hit bool
			v, err := r.fn(Input{Value: row[r.index], Row: row, Index: r.index, Hit: &hit})
			if err != nil {
				return sqlvalue.Value{}, fmt.Errorf("column %q (rule %s): %w", r.col, r.spec, err)
			}
			if hit && r.hits != nil {
				r.hits.Add(1)
			}
			return v, nil
		}
		if r.hits != nil && !row[hit].IsNull() {
			r.hits.Add(1)
		}
		v, err := r.fn(Input{Value: row[r.index], Row: row, Index: r.index})
		if err != nil {
			return sqlvalue.Value{}, fmt.Errorf("column %q (rule %s): %w", r.col, r.spec, err)
		}
		return v, nil
	}
	// The derive rules go last: they read the values the others wrote. No derive
	// rule reads another (checkDerive), so they can be written one by one.
	var plain, derived []plannedRule
	for _, r := range rules {
		if r.derived {
			derived = append(derived, r)
		} else {
			plain = append(plain, r)
		}
	}
	applyPlain := func(row []sqlvalue.Value) error {
		out := make([]sqlvalue.Value, len(plain))
		for i, r := range plain {
			v, err := apply(row, r)
			if err != nil {
				return err
			}
			out[i] = v
		}
		for i, r := range plain {
			row[r.index] = out[i]
		}
		return nil
	}
	if len(plain) == 1 && len(derived) == 0 {
		r := plain[0]
		return func(row []sqlvalue.Value) error {
			info.rows.Add(1)
			v, err := apply(row, r)
			if err != nil {
				return err
			}
			row[r.index] = v
			return nil
		}, nil
	}
	if len(derived) == 0 {
		return func(row []sqlvalue.Value) error {
			info.rows.Add(1)
			return applyPlain(row)
		}, nil
	}
	return func(row []sqlvalue.Value) error {
		info.rows.Add(1)
		if err := applyPlain(row); err != nil {
			return err
		}
		for _, r := range derived {
			v, err := apply(row, r)
			if err != nil {
				return err
			}
			row[r.index] = v
		}
		return nil
	}, nil
}
