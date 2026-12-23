package writer

import "slices"

// The columns of a PostgreSQL view that another view reads (design section
// 21.6). Only a column that passes a boolean column through is recorded: it is
// boolean in PostgreSQL too. The type of an expression is not inferred.

// addView records the boolean columns of the view name, whose body is toks, with
// the columns resolved in resolved. A UNION that PostgreSQL accepts is boolean at
// a position where any of its branches is.
func (env *pgViewEnv) addView(name string, toks []viewTok, resolved map[*viewTok]pgColumn) {
	m := newPGMixed(toks, resolved)
	columns, names := m.selectColumns(pgBranches(m.sig))
	for i, column := range names {
		isBoolean := func(o pgOperand) bool { return o.class == pgBoolean }
		if column == "" || !slices.ContainsFunc(columns[i], isBoolean) {
			continue
		}
		if env.Views == nil {
			env.Views = map[string]map[string]pgColumn{}
		}
		if env.Views[name] == nil {
			env.Views[name] = map[string]pgColumn{}
		}
		env.Views[name][column] = pgColumn{Boolean: true, View: name}
	}
}
