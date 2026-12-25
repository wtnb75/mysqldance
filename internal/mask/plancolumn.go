package mask

import (
	"errors"
	"fmt"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// Column returns the function that makes the masked value of one column from a
// value given on its own (B-200, mask-value): the transform of the rule of that
// column, which is the one a dump applies. The other cells of the row are NULL,
// since only this value is known, so the column must not depend on another one:
// a derive rule is refused. cols are the columns of the table, as for Table, and
// are checked in the same way. An error names the column and the rule, never a
// value.
//
// The function is the dump's own Func, called with the one value, so the same
// salt gives the bytes of the dump. It does not count the hits of the plan.
func (p *Plan) Column(db, table string, cols []sqlvalue.Column, column string) (func(v sqlvalue.Value) (sqlvalue.Value, error), error) {
	if p == nil {
		return nil, errors.New("there is no rule plan")
	}
	var found []plannedRule
	for _, r := range p.tables[planKey(db, table)] {
		if strings.EqualFold(r.col, column) {
			found = append(found, r)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no masking rule changes a value of column %s.%s.%s (a keep rule, a quasi mark and a column without a rule do not)", db, table, column)
	}
	if len(found) > 1 {
		return nil, fmt.Errorf("column %s.%s.%s has %d rules", db, table, column, len(found))
	}
	r := found[0]
	if r.index < 0 || r.index >= len(cols) || !strings.EqualFold(cols[r.index].Name, r.col) {
		return nil, fmt.Errorf("rule %s: column %q is not where it was when the rules were checked", r.spec, r.col)
	}
	if r.derived {
		return nil, fmt.Errorf("rule %s: the column is derived from another column (%q), whose value is not given", r.spec, r.fromCol)
	}
	if r.readsCol != "" {
		return nil, fmt.Errorf("rule %s: the transform reads another column of the row (%q), whose value is not given", r.spec, r.readsCol)
	}
	if r.fn == nil {
		return nil, fmt.Errorf("rule %s: the transform has no implementation", r.spec)
	}
	return func(v sqlvalue.Value) (sqlvalue.Value, error) {
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, nil, true)
		}
		row[r.index] = v
		in := Input{Value: v, Row: row, Index: r.index}
		if r.ownHits {
			in.Hit = new(bool)
		}
		out, err := r.fn(in)
		if err != nil {
			return sqlvalue.Value{}, fmt.Errorf("column %q (rule %s): %w", r.col, r.spec, err)
		}
		return out, nil
	}, nil
}
