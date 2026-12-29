package writer

import "slices"

// The columns of a PostgreSQL view that another view reads (design section
// 21.6). A column that passes a column through keeps whether it is boolean, so
// it is judged like that column, and keeps its type when every branch passes a
// column of that type. The type of an expression is not inferred.

// addView records the columns of the view name, whose body is toks, with the
// columns resolved in resolved. A UNION that PostgreSQL accepts is boolean at a
// position where any of its branches is (a boolean column, a boolean COALESCE,
// IFNULL or NULLIF). A position is not boolean only when every branch passes a
// column that is not. Other positions are not recorded.
func (env *pgViewEnv) addView(name string, toks []viewTok, resolved map[*viewTok]pgColumn) {
	m := newPGMixed(toks, resolved, env)
	branches := pgSelects(m.sig)
	columns, names := m.selectColumns(branches)
	for i, column := range names {
		isBoolean := func(o pgOperand) bool { return o.class == pgBoolean }
		isOther := func(o pgOperand) bool { return o.class == pgNumber && o.column }
		boolean := slices.ContainsFunc(columns[i], isBoolean)
		// selectColumns leaves out a branch that it cannot read.
		other := len(columns[i]) == len(branches) &&
			!slices.ContainsFunc(columns[i], func(o pgOperand) bool { return !isOther(o) })
		if column == "" || !boolean && !other {
			continue
		}
		if env.Views == nil {
			env.Views = map[string]map[string]pgColumn{}
		}
		if env.Views[name] == nil {
			env.Views[name] = map[string]pgColumn{}
		}
		kind := pgTypeUnknown
		if len(columns[i]) == len(branches) && !slices.ContainsFunc(columns[i], func(o pgOperand) bool {
			return !o.column || o.kind != columns[i][0].kind
		}) {
			kind = columns[i][0].kind
		}
		env.Views[name][column] = pgColumn{Boolean: boolean, Kind: kind, View: name}
	}
}

// pgBooleanColumns returns the output columns of a derived table or a view body
// whose type is known to be boolean (a boolean column passed through, any side
// of a UNION, or a COALESCE, IFNULL or NULLIF of boolean operands).
func pgBooleanColumns(toks []viewTok, resolved map[*viewTok]pgColumn, env *pgViewEnv) map[string]pgColumn {
	m := newPGMixed(toks, resolved, env)
	branches := pgSelects(m.sig)
	columns, names := m.selectColumns(branches)
	out := map[string]pgColumn{}
	for i, name := range names {
		if name == "" {
			continue
		}
		if slices.ContainsFunc(columns[i], func(o pgOperand) bool { return o.class == pgBoolean }) {
			out[name] = pgColumn{Boolean: true, Kind: pgTypeUnknown}
		}
	}
	return out
}
