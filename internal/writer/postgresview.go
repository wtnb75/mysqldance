package writer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// PostgreSQL checks a view when it is created: a type that does not fit an
// operator, or a column that is selected without being grouped, is an error, and
// the error stops the restore. So besides the allow list that SQLite uses, the
// shapes that are refused are found here and the view is not output. Most are
// certain to be refused; a few (an expression over a GROUP BY expression, see
// checkGroupBy) are refused on purpose although PostgreSQL would accept them.
// What cannot be found without the types of the expressions is left to the
// PostgreSQL integration tests.

// pgViewEnv is what the checks need to know about the tables and the views of
// the database.
type pgViewEnv struct {
	// Tables maps a table to its columns. A column of a view whose table is
	// known (see resolvePGColumns) is judged by it.
	Tables map[string]map[string]pgColumn
	// Views maps a view that is output to those of its columns whose type is
	// known (see addView): boolean, or passed through from a column that is not.
	// It grows as the views are converted, in dependency order.
	Views map[string]map[string]pgColumn
	// BoolCols holds the names of the columns that become boolean (TINYINT(1)),
	// in any table. It judges a column whose table is not known (of a derived
	// table or a subquery, or a column of a view that is not in Views): an
	// integer column named like a boolean column of another table is then
	// treated as boolean (the view is refused, never wrong).
	BoolCols map[string]bool
	// PKs maps a table to the columns of its primary key.
	PKs map[string][]string
	// NotOut holds the names of the columns that are not output (generated
	// columns), in any table, for the same use as BoolCols. A view that reads
	// one fails when PostgreSQL creates it.
	NotOut map[string]bool
}

// pgColumn is what the checks need to know about one column of a table.
type pgColumn struct {
	Boolean   bool        // becomes boolean
	Generated bool        // is not output
	Kind      pgTypeClass // the broad type of the column, when known
	// View is the view the column is read from; empty for a column of a table.
	View string
}

// columnName is how a warning names a column. The view is given for a column of
// one, as no table may have a column of that name.
func columnName(name, view string) string {
	if view == "" {
		return sqlvalue.QuoteIdent(name)
	}
	return sqlvalue.QuoteIdent(name) + " of the view " + sqlvalue.QuoteIdent(view)
}

func newPGViewEnv(defs map[string]source.TableDef) pgViewEnv {
	env := pgViewEnv{Tables: map[string]map[string]pgColumn{}, BoolCols: map[string]bool{}, PKs: map[string][]string{},
		NotOut: map[string]bool{}}
	for table, def := range defs {
		env.Tables[table] = make(map[string]pgColumn, len(def.Columns))
		for _, c := range def.Columns {
			env.Tables[table][c.Name] = pgColumn{Boolean: isPGBoolean(c), Generated: c.Generated, Kind: pgColumnKind(c)}
			if c.Generated {
				env.NotOut[c.Name] = true
			}
			if isPGBoolean(c) {
				env.BoolCols[c.Name] = true
			}
		}
		for _, ix := range def.Indexes {
			if ix.Name != "PRIMARY" {
				continue
			}
			cols := make([]string, 0, len(ix.Parts))
			for _, p := range ix.Parts {
				cols = append(cols, p.Column)
			}
			env.PKs[table] = cols
		}
	}
	return env
}

// pgViewFuncs are the functions PostgreSQL has with the MySQL meaning. ROUND is
// not one of them: PostgreSQL rounds only numeric (not double precision) to a
// number of digits, and the type of a column is not known here.
var pgViewFuncs = setOf("count", "sum", "min", "max", "avg", "coalesce", "ifnull", "nullif", "abs",
	"upper", "lower", "substr", "trim", "replace")

var pgDialect = &viewDialect{
	target: "PostgreSQL",
	funcs:  pgViewFuncs,
	ident: func(tok string) (string, string) {
		name := unquoteIdent(tok)
		if len(name) > pgMaxIdent {
			return "", fmt.Sprintf("the name %s is %d bytes, over PostgreSQL's %d-byte limit for names",
				sqlvalue.QuoteIdent(name), len(name), pgMaxIdent)
		}
		return sqlvalue.QuotePGIdent(name), ""
	},
	str: func(v string) (string, string) {
		lit, err := sqlvalue.PostgresLiteral(sqlvalue.PGColumn{Kind: sqlvalue.PGText}, []byte(v), false)
		if err != nil {
			return "", "a string literal cannot be converted to PostgreSQL: " + err.Error()
		}
		return lit, ""
	},
	note: "PostgreSQL compares and sorts text by its own collation, not MySQL's, puts NULL last in an ascending order, " +
		"and divides integers as integers",
	postgresql: true,
}

// cockroachDialect is the PostgreSQL dialect with CockroachDB's extra refusals
// (B-296).
var cockroachDialect = func() *viewDialect {
	d := *pgDialect
	d.cockroach = true
	return &d
}()

// convertPostgresView converts a view for PostgreSQL; see convertView.
func convertPostgresView(name, create string, env pgViewEnv) (stmt string, caution []string, reason string) {
	return convertView(pgDialect, &env, nil, name, create)
}

// convertCockroachDBView converts a view for CockroachDB; see convertView.
func convertCockroachDBView(name, create string, env pgViewEnv) (stmt string, caution []string, reason string) {
	return convertView(cockroachDialect, &env, nil, name, create)
}

// boolCallRefused are the functions whose arguments cannot be boolean in
// PostgreSQL: SUM(boolean) and the like do not exist, and CONCAT of a boolean
// gives true/false where MySQL gives 1/0.
var boolCallRefused = setOf("sum", "avg", "abs", "min", "max", "upper", "lower", "substr", "trim", "replace", "concat",
	"coalesce", "nullif")

var numericOps = setOf("+", "-", "*", "/", "%")
var compareOps = setOf("=", "<", ">", "<=", ">=", "<>", "!=")

// checkBool refuses the view when the identifier toks[i] is a boolean column
// used as a number: in arithmetic, compared with a number, or as the argument
// of a function that takes no boolean. A boolean column that is only selected,
// or used as a condition, passes. It returns false (with the reason set) when
// the view is refused.
func (c *viewConv) checkBool(toks []viewTok, i int) bool {
	name := unquoteIdent(toks[i].text)
	boolean, generated := c.env.BoolCols[c.colKey(name)], c.env.NotOut[c.colKey(name)]
	view := ""
	resolvedCol := false
	if col, ok := c.resolved[&toks[i]]; ok {
		if (boolean || generated) && !col.Boolean && !col.Generated {
			return c.checkSharedName(toks, i, columnName(name, col.View))
		}
		boolean, generated, view = col.Boolean, col.Generated, col.View
		resolvedCol = true
	}
	if !boolean && !generated {
		return true
	}
	// Only the column of a "table.column" reference counts: the table name and
	// an alias (after AS) can have the same name. A CHECK constraint names its
	// columns bare, and nothing else in it can have a column's name.
	p := prevSignificant(toks, i)
	qualified := p >= 0 && toks[p].kind == tokOp && toks[p].text == "."
	if !qualified && !c.bare {
		return true
	}
	if generated {
		// PostgreSQL checks the columns when the view is created.
		c.reason = fmt.Sprintf("it reads the column %s, which is a generated column and is not output", sqlvalue.QuoteIdent(name))
		return false
	}
	because := func(how string) bool {
		c.reason = fmt.Sprintf("the boolean column %s (TINYINT(1) becomes boolean) is used %s", columnName(name, view), how)
		return false
	}
	refuse := func(what string) bool { return because(what + ", which PostgreSQL does not allow") }
	if n := len(c.calls); n > 0 && boolCallRefused[c.calls[n-1]] {
		// A view checks COALESCE, IFNULL and NULLIF with a resolved boolean
		// column after the conversion (see booleanCalls): it may pass when
		// every argument is boolean.
		relaxed := !c.bare && resolvedCol && (c.calls[n-1] == "coalesce" || c.calls[n-1] == "nullif")
		if !relaxed {
			return refuse("as an argument of " + strings.ToUpper(c.calls[n-1]) + "()")
		}
	}
	// The operators on either side, and the operand on their far side.
	// first is the start of the reference: the table name of "table.column", or
	// the column itself.
	first := i
	if qualified {
		first = prevSignificant(toks, p)
	}
	if first >= 0 {
		// The operator is before the reference.
		if o := prevSignificant(toks, first); o >= 0 && toks[o].kind == tokOp {
			if numericOps[toks[o].text] {
				return refuse("in arithmetic")
			}
			if compareOps[toks[o].text] {
				if f := prevSignificant(toks, o); f >= 0 {
					if toks[f].kind == tokNumber {
						return refuse("in a comparison with a number")
					}
					if c.notBoolColumn(toks[f]) {
						return refuse("in a comparison with the column " + sqlvalue.QuoteIdent(unquoteIdent(toks[f].text)) + ", which is not boolean")
					}
				}
			}
		}
	}
	w := nextSignificant(toks, i+1)
	if w < len(toks) && isWord(toks[w], "not") {
		w = nextSignificant(toks, w+1)
	}
	if w < len(toks) && (isWord(toks[w], "in") || isWord(toks[w], "between")) {
		// A view judges the operands after the conversion (see checkBooleanIn
		// and checkBooleanBetween): they may all be boolean.
		if c.bare || !resolvedCol {
			return because("with IN or BETWEEN, whose other operands are not checked for their type")
		}
	}
	if o := nextSignificant(toks, i+1); o < len(toks) && toks[o].kind == tokOp {
		if numericOps[toks[o].text] {
			return refuse("in arithmetic")
		}
		if compareOps[toks[o].text] {
			f := nextSignificant(toks, o+1)
			// A sign belongs to the number after it (flag <> -1).
			if f < len(toks) && toks[f].kind == tokOp && (toks[f].text == "-" || toks[f].text == "+") {
				f = nextSignificant(toks, f+1)
			}
			if f < len(toks) {
				if toks[f].kind == tokNumber {
					return refuse("in a comparison with a number")
				}
				if c.notBoolColumn(toks[f]) {
					return refuse("in a comparison with the column " + sqlvalue.QuoteIdent(unquoteIdent(toks[f].text)) + ", which is not boolean")
				}
			}
		}
	}
	return true
}

// checkSharedName is for the column at toks[i] that is neither boolean nor
// generated by its table, but is named like such a column of another table.
// Judged by the name alone it would be refused next to the shapes below; it is
// output there only when the other side cannot give a boolean. The types of two
// columns are compared by checkPGMixed, not here, and only the operands next to the column
// are looked at. toks are the arguments of the innermost call, if there is one.
// column names the column in the reason.
func (c *viewConv) checkSharedName(toks []viewTok, i int, column string) bool {
	refuse := func(what string) bool {
		c.reason = fmt.Sprintf("the column %s is %s, and another table has a boolean or generated column of that name",
			column, what)
		return false
	}
	if n := len(c.calls); n > 0 && (c.calls[n-1] == "coalesce" || c.calls[n-1] == "nullif") && mayBeBool(toks) {
		return refuse("an argument of " + strings.ToUpper(c.calls[n-1]) + "() together with what may be a boolean")
	}
	// The column is written "table.column": first is the table name.
	first := prevSignificant(toks, prevSignificant(toks, i))
	isArith := func(j int) bool { return j >= 0 && j < len(toks) && toks[j].kind == tokOp && numericOps[toks[j].text] }
	if o := prevSignificant(toks, first); isArith(o) && boolBefore(toks, o) ||
		isArith(nextSignificant(toks, i+1)) && boolAfter(toks, nextSignificant(toks, i+1)) {
		return refuse("used in arithmetic with what may be a boolean")
	}
	w := nextSignificant(toks, i+1)
	if w < len(toks) && isWord(toks[w], "not") {
		w = nextSignificant(toks, w+1)
	}
	if w >= len(toks) || !isWord(toks[w], "in") && !isWord(toks[w], "between") {
		return true
	}
	const what = "compared by IN or BETWEEN with something other than literals"
	j := nextSignificant(toks, w+1)
	if isWord(toks[w], "in") {
		if j >= len(toks) || toks[j].text != "(" || literalEnd(toks, j) < 0 {
			return refuse(what)
		}
		return true
	}
	lo := literalEnd(toks, j)
	if lo < 0 {
		return refuse(what)
	}
	and := nextSignificant(toks, lo)
	if and >= len(toks) || !isWord(toks[and], "and") {
		return refuse(what)
	}
	end := literalEnd(toks, nextSignificant(toks, and+1))
	if end < 0 || isArith(nextSignificant(toks, end)) {
		return refuse(what)
	}
	return true
}

// literalEnd returns the index after the operand that starts at toks[i] when it
// is made of literals only: a number, a string, NULL, or a parenthesis holding
// those, commas and arithmetic, each possibly signed. Otherwise it returns -1.
func literalEnd(toks []viewTok, i int) int {
	for i < len(toks) && toks[i].kind == tokOp && (toks[i].text == "-" || toks[i].text == "+") {
		i = nextSignificant(toks, i+1)
	}
	if i >= len(toks) {
		return -1
	}
	literal := func(t viewTok) bool {
		return t.kind == tokSpace || t.kind == tokNumber || t.kind == tokString || isWord(t, "null")
	}
	if t := toks[i]; t.kind != tokOp || t.text != "(" {
		if t.kind == tokSpace || !literal(t) {
			return -1
		}
		return i + 1
	}
	end := matchingParen(toks, i)
	if end < 0 {
		return -1
	}
	for _, t := range toks[i : end+1] {
		if !literal(t) && (t.kind != tokOp || t.text != "(" && t.text != ")" && t.text != "," && !numericOps[t.text]) {
			return -1
		}
	}
	return end + 1
}

// boolWords are the words that show that an expression may be a boolean in
// PostgreSQL, or holds one that no operator is next to (a subquery, CASE, IF).
var boolWords = setOf("true", "false", "exists", "is", "like", "in", "between", "not", "and", "or",
	"select", "case", "if")

func mayBeBool(toks []viewTok) bool {
	return slices.ContainsFunc(toks, func(t viewTok) bool {
		return t.kind == tokWord && boolWords[strings.ToLower(t.text)] || t.kind == tokOp && compareOps[t.text]
	})
}

// boolAfter reports whether the operand after the operator at toks[op] may be a
// boolean. A column passes: a boolean one is refused by its own check.
func boolAfter(toks []viewTok, op int) bool {
	i := nextSignificant(toks, op+1)
	for i < len(toks) && toks[i].kind == tokOp && (toks[i].text == "-" || toks[i].text == "+") {
		i = nextSignificant(toks, i+1)
	}
	if i >= len(toks) {
		return false
	}
	start := i
	if toks[i].kind == tokWord { // a function name, or a word such as TRUE
		if mayBeBool(toks[i : i+1]) {
			return true
		}
		i = nextSignificant(toks, i+1)
	}
	if i >= len(toks) || toks[i].kind != tokOp || toks[i].text != "(" {
		return false
	}
	end := matchingParen(toks, i)
	return end < 0 || mayBeBool(toks[start:end])
}

// boolBefore is boolAfter for the operand before the operator at toks[op]. An
// operator with no operand before it is a sign.
func boolBefore(toks []viewTok, op int) bool {
	i := prevSignificant(toks, op)
	switch {
	case i < 0:
		return false
	case toks[i].kind == tokWord:
		return isWord(toks[i], "true") || isWord(toks[i], "false") || isWord(toks[i], "end")
	case toks[i].kind != tokOp || toks[i].text != ")":
		return false
	}
	depth := 0
	for j := i; j >= 0; j-- {
		if toks[j].kind != tokOp {
			continue
		}
		switch toks[j].text {
		case ")":
			depth++
		case "(":
			if depth--; depth == 0 {
				// EXISTS(...) and IF(...) are told by the word before.
				if w := prevSignificant(toks, j); w >= 0 && (isWord(toks[w], "exists") || isWord(toks[w], "if")) {
					return true
				}
				return mayBeBool(toks[j:i])
			}
		}
	}
	return true
}

// colKey is the key of a column name in env: a CHECK constraint names its
// columns as typed (MariaDB keeps the case of the clause), and names do not
// depend on case, so env holds them in lower case there.
func (c *viewConv) colKey(name string) string {
	if c.bare {
		return strings.ToLower(name)
	}
	return name
}

// notBoolColumn reports whether t is a column of a CHECK constraint that is not
// boolean: PostgreSQL has no comparison of it with a boolean. Two columns of a
// view are compared by checkPGMixed, so only a CHECK counts here.
func (c *viewConv) notBoolColumn(t viewTok) bool {
	return c.bare && t.kind == tokIdent && !c.env.BoolCols[c.colKey(unquoteIdent(t.text))]
}

// unquoteIdent returns the name inside a backtick-quoted identifier token.
func unquoteIdent(tok string) string {
	return strings.ReplaceAll(tok[1:len(tok)-1], "``", "`")
}

// isStringLiteral reports whether toks is one string literal and white space.
func isStringLiteral(toks []viewTok) bool {
	n := 0
	for _, t := range toks {
		switch t.kind {
		case tokSpace:
		case tokString:
			n++
		default:
			return false
		}
	}
	return n == 1
}

// prevSignificant returns the index of the last token before i that is not
// white space, or -1.
func prevSignificant(toks []viewTok, i int) int {
	for i--; i >= 0; i-- {
		if toks[i].kind != tokSpace {
			return i
		}
	}
	return -1
}

// limit rewrites MySQL's "LIMIT offset,count" at toks[i] as "LIMIT count OFFSET
// offset", which is all PostgreSQL takes. It returns the index of the last token
// it used and the text; the text is empty when the clause needs no rewriting.
func (c *viewConv) limit(toks []viewTok, i int) (end int, out string) {
	a := nextSignificant(toks, i+1)
	if a >= len(toks) || toks[a].kind != tokNumber {
		c.fail("LIMIT with something other than numbers")
		return 0, ""
	}
	comma := nextSignificant(toks, a+1)
	if comma >= len(toks) || toks[comma].kind != tokOp || toks[comma].text != "," {
		return 0, ""
	}
	b := nextSignificant(toks, comma+1)
	if b >= len(toks) || toks[b].kind != tokNumber {
		c.fail("LIMIT with something other than numbers")
		return 0, ""
	}
	// MySQL's way to skip rows without a limit is a count of 2^64-1, which
	// PostgreSQL's bigint cannot hold.
	for _, n := range []string{toks[a].text, toks[b].text} {
		if _, err := strconv.ParseInt(n, 10, 64); err != nil {
			c.fail("LIMIT with the number %s", n)
			return 0, ""
		}
	}
	return b, toks[i].text + " " + toks[b].text + " offset " + toks[a].text
}

var aggregateFuncs = setOf("count", "sum", "min", "max", "avg")

// checkGroupBy refuses a view whose GROUP BY leaves a selected column
// ungrouped: MySQL (with ONLY_FULL_GROUP_BY) accepts a column that depends on
// the grouped columns, and so does PostgreSQL, but only through a primary key
// that is wholly grouped. It also refuses an alias read in HAVING (see
// checkHaving) and an ungrouped column in ORDER BY (see checkOrderBy). A
// selected expression is grouped when the same text is in the GROUP BY or every
// column it reads is grouped (see ungroupedSelected); one with an aggregate or a
// subquery is not checked. So an expression over a grouped expression
// (concat(upper(a), 'x') under GROUP BY upper(a)) is refused although
// PostgreSQL accepts it. A WITH ROLLUP clause is read as part of the last
// grouping item, so that item is not grouped here. Without GROUP BY,
// see checkUngrouped; with or without it, see checkOrderAlias. Only the query
// itself and each SELECT of a UNION (see pgSelects) are checked, not subqueries.
func checkGroupBy(toks []viewTok, env *pgViewEnv) string {
	var sig []viewTok
	for _, t := range toks {
		if t.kind != tokSpace {
			sig = append(sig, t)
		}
	}
	for _, s := range pgSelects(sig) {
		branch := sig[s.Start:s.End]
		if reason := checkBranchGroupBy(branch, env); reason != "" {
			return reason
		}
		if reason := checkOrderAlias(branch); reason != "" {
			return reason
		}
	}
	// The ORDER BY after a UNION in parentheses is in no SELECT.
	return checkOrderAlias(sig)
}

func isWord(t viewTok, w string) bool { return t.kind == tokWord && strings.EqualFold(t.text, w) }

// depth0 returns the indexes of the tokens of sig at depth 0 for which f is true.
func depth0(sig []viewTok, f func(i int) bool) []int {
	var out []int
	depth := 0
	for i, t := range sig {
		if t.kind == tokOp && t.text == ")" {
			depth--
		}
		if depth == 0 && f(i) {
			out = append(out, i)
		}
		if t.kind == tokOp && t.text == "(" {
			depth++
		}
	}
	return out
}

// splitTop splits sig at the commas of depth 0.
func splitTop(sig []viewTok) [][]viewTok {
	var out [][]viewTok
	prev := 0
	for _, i := range depth0(sig, func(i int) bool { return sig[i].kind == tokOp && sig[i].text == "," }) {
		out = append(out, sig[prev:i])
		prev = i + 1
	}
	return append(out, sig[prev:])
}

func joinToks(sig []viewTok) string {
	var b strings.Builder
	for _, t := range sig {
		if t.kind == tokString {
			b.WriteString("'" + t.text + "'")
			continue
		}
		b.WriteString(t.text)
	}
	return b.String()
}

func checkBranchGroupBy(sig []viewTok, env *pgViewEnv) string {
	if len(sig) == 0 || !isWord(sig[0], "select") {
		return ""
	}
	// Also without GROUP BY: an aggregate query has HAVING on its own.
	if reason := checkHaving(sig); reason != "" {
		return reason
	}
	groups := depth0(sig, func(i int) bool {
		return isWord(sig[i], "group") && i+1 < len(sig) && isWord(sig[i+1], "by")
	})
	froms := depth0(sig, func(i int) bool { return isWord(sig[i], "from") })
	if len(groups) == 0 {
		return checkUngrouped(sig)
	}
	if len(froms) == 0 {
		return ""
	}
	list := sig[1:froms[0]]
	if len(list) > 0 && isWord(list[0], "distinct") {
		list = list[1:]
	}
	rest := sig[groups[0]+2:]
	if ends := depth0(rest, func(i int) bool {
		return isWord(rest[i], "having") || isWord(rest[i], "order") || isWord(rest[i], "limit")
	}); len(ends) > 0 {
		rest = rest[:ends[0]]
	}
	grouped := map[string]bool{}
	plainGroups := true
	for _, g := range splitTop(rest) {
		grouped[joinToks(g)] = true
		plainGroups = plainGroups && isColumn(g)
	}
	tables := pgFromTables(sig)
	for _, item := range splitTop(list) {
		if n := len(item); n >= 2 && isWord(item[n-2], "as") {
			item = item[:n-2]
		}
		if grouped[joinToks(item)] || hasAggregate(item) || hasSelect(item) || !hasColumn(item) {
			continue
		}
		if name := ungroupedSelected(item, grouped, tables, env); name != "" {
			return fmt.Sprintf("it selects %s without grouping it (PostgreSQL accepts that only for the columns of a grouped primary key)",
				name)
		}
	}
	return checkOrderBy(sig, grouped, plainGroups, tables, env)
}

// ungroupedSelected returns what keeps an item of the SELECT list from being
// grouped, or "": the first column that is neither in the GROUP BY nor of a
// grouped primary key, or the whole item when it holds a name that is not part
// of a column written with its table.
func ungroupedSelected(item sigToks, grouped map[string]bool, tables map[string]string, env *pgViewEnv) string {
	names := 0
	for _, column := range ungroupedColumns(item) {
		if !columnGrouped(column, grouped, tables, env) {
			return joinToks(column)
		}
		names += countNames(column)
	}
	if names != countNames(item) {
		return joinToks(item)
	}
	return ""
}

// countNames returns the number of identifiers in toks.
func countNames(toks []viewTok) int {
	n := 0
	for _, t := range toks {
		if t.kind == tokIdent {
			n++
		}
	}
	return n
}

// columnGrouped reports whether the column is in the GROUP BY, or belongs to a
// table whose whole primary key is. tables maps a qualifier of the FROM to its
// table; a derived table has none.
func columnGrouped(column sigToks, grouped map[string]bool, tables map[string]string, env *pgViewEnv) bool {
	if grouped[joinToks(column)] {
		return true
	}
	if len(column) != 3 {
		return false
	}
	qualifier := unquoteIdent(column[0].text)
	pk := env.PKs[tables[qualifier]]
	return len(pk) > 0 && allGrouped(qualifier, pk, grouped)
}

// checkHaving refuses an alias of the SELECT list read in HAVING: MySQL prints
// a column there with its table and an alias without, and PostgreSQL does not
// know the alias there. Subqueries are not checked.
func checkHaving(sig sigToks) string {
	cond, _ := havingCond(sig)
	for i := 0; i < len(cond); i++ {
		if end := subqueryEnd(cond, i); end >= 0 {
			i = end
			continue
		}
		if cond[i].kind == tokIdent && !cond.op(i-1, ".") && !cond.op(i+1, ".") {
			return fmt.Sprintf("it reads %s in HAVING by a name without a table (an alias of the SELECT list), which PostgreSQL does not accept",
				cond[i].text)
		}
	}
	return ""
}

// checkUngrouped checks a query without GROUP BY. PostgreSQL refuses a column
// outside an aggregate in its HAVING, and in its ORDER BY when the query is an
// aggregate one (it has HAVING or an aggregate of its own); no primary key
// groups anything there. The SELECT list of an aggregate query is not checked.
func checkUngrouped(sig sigToks) string {
	if cond, ok := havingCond(sig); ok {
		if columns := ungroupedColumns(cond); len(columns) > 0 {
			return fmt.Sprintf("it reads %s in HAVING without GROUP BY, which PostgreSQL does not accept",
				joinToks(columns[0]))
		}
	} else if !hasOwnAggregate(sig) {
		return ""
	}
	for _, item := range orderItems(sig) {
		if columns := ungroupedColumns(item); len(columns) > 0 {
			return fmt.Sprintf("it orders by %s in an aggregate query without GROUP BY, which PostgreSQL does not accept",
				joinToks(columns[0]))
		}
	}
	return ""
}

// checkOrderAlias refuses an alias of the SELECT list inside an ORDER BY
// expression: PostgreSQL knows an alias there only as a whole item. MySQL
// prints a column with its table and an alias without. Subqueries are not
// checked.
func checkOrderAlias(sig sigToks) string {
	for _, item := range orderItems(sig) {
		// Parentheses around the whole item do not make it an expression.
		for item.op(0, "(") && subqueryEnd(item, 0) < 0 && matchingParen(item, 0) == len(item)-1 {
			item = item[1 : len(item)-1]
		}
		if len(item) == 1 {
			continue
		}
		for i := 0; i < len(item); i++ {
			if end := subqueryEnd(item, i); end >= 0 {
				i = end
				continue
			}
			if item[i].kind == tokIdent && !item.op(i-1, ".") && !item.op(i+1, ".") {
				return fmt.Sprintf("it reads %s in an ORDER BY expression by a name without a table (an alias of the SELECT list), which PostgreSQL does not accept",
					item[i].text)
			}
		}
	}
	return ""
}

// orderItems returns the items of the ORDER BY outside any parenthesis, without
// their asc or desc.
func orderItems(sig sigToks) []sigToks {
	orders := depth0(sig, func(i int) bool { return isWord(sig[i], "order") && i+1 < len(sig) && isWord(sig[i+1], "by") })
	if len(orders) == 0 {
		return nil
	}
	rest := sig[orders[0]+2:]
	if ends := depth0(rest, func(i int) bool { return isWord(rest[i], "limit") }); len(ends) > 0 {
		rest = rest[:ends[0]]
	}
	var out []sigToks
	for _, part := range splitTop(rest) {
		item := sigToks(part)
		if n := len(item); n > 0 && (isWord(item[n-1], "asc") || isWord(item[n-1], "desc")) {
			item = item[:n-1]
		}
		out = append(out, item)
	}
	return out
}

// ungroupedColumns returns the columns written with their table that are read
// outside aggregates and subqueries.
func ungroupedColumns(sig sigToks) []sigToks {
	var out []sigToks
	for i := 0; i < len(sig); i++ {
		if end := subqueryEnd(sig, i); end >= 0 {
			i = end
			continue
		}
		if isAggregateAt(sig, i) {
			if end := matchingParen(sig, i+1); end >= 0 {
				i = end
				continue
			}
		}
		if sig[i].kind != tokIdent || !sig.op(i+1, ".") {
			continue
		}
		end := i + 1
		for sig.op(end, ".") {
			end += 2
		}
		out = append(out, sig[i:min(end, len(sig))])
		i = end - 1
	}
	return out
}

// hasOwnAggregate reports whether sig holds an aggregate outside subqueries.
func hasOwnAggregate(sig sigToks) bool {
	for i := 0; i < len(sig); i++ {
		if end := subqueryEnd(sig, i); end >= 0 {
			i = end
			continue
		}
		if isAggregateAt(sig, i) {
			return true
		}
	}
	return false
}

// isAggregateAt reports whether a call of an aggregate starts at sig[i].
func isAggregateAt(sig sigToks, i int) bool {
	return sig[i].kind == tokWord && aggregateFuncs[strings.ToLower(sig[i].text)] && sig.op(i+1, "(")
}

// havingCond returns the condition of the HAVING outside any parenthesis; ok is
// false when there is none.
func havingCond(sig sigToks) (cond sigToks, ok bool) {
	havings := depth0(sig, func(i int) bool { return isWord(sig[i], "having") })
	if len(havings) == 0 {
		return nil, false
	}
	cond = sig[havings[0]+1:]
	if ends := depth0(cond, func(i int) bool { return isWord(cond[i], "order") || isWord(cond[i], "limit") }); len(ends) > 0 {
		cond = cond[:ends[0]]
	}
	return cond, true
}

// checkOrderBy refuses a grouped query that orders by an ungrouped column,
// with the same primary key exemption as the SELECT list (see columnGrouped).
// When every GROUP BY item is a column, each column of an ORDER BY expression is
// checked, except in aggregates and subqueries. Otherwise the expression may be built on a grouped expression,
// so only an item that is a column is checked. A name without a table is an
// output column.
func checkOrderBy(sig sigToks, grouped map[string]bool, plainGroups bool, tables map[string]string, env *pgViewEnv) string {
	for _, item := range orderItems(sig) {
		if grouped[joinToks(item)] || !plainGroups && !isColumn(item) {
			continue
		}
		for _, column := range ungroupedColumns(item) {
			if columnGrouped(column, grouped, tables, env) {
				continue
			}
			return fmt.Sprintf("it orders by %s without grouping it (PostgreSQL accepts that only for the columns of a grouped primary key)",
				joinToks(column))
		}
	}
	return ""
}

// subqueryEnd returns the index of the parenthesis that closes the subquery
// opened at sig[i], or -1 when no subquery starts there.
func subqueryEnd(sig sigToks, i int) int {
	if !sig.op(i, "(") {
		return -1
	}
	end := matchingParen(sig, i)
	if end < 0 || !isSubquery(sig[i+1:end]) {
		return -1
	}
	return end
}

// isColumn reports whether toks is a column written with its table.
func isColumn(toks []viewTok) bool {
	if len(toks) < 3 || len(toks)%2 == 0 {
		return false
	}
	for i, t := range toks {
		if i%2 == 0 && t.kind != tokIdent || i%2 == 1 && (t.kind != tokOp || t.text != ".") {
			return false
		}
	}
	return true
}

// allGrouped reports whether every column of pk is grouped under qualifier.
func allGrouped(qualifier string, pk []string, grouped map[string]bool) bool {
	for _, col := range pk {
		if !grouped[sqlvalue.QuoteIdent(qualifier)+"."+sqlvalue.QuoteIdent(col)] {
			return false
		}
	}
	return true
}

// hasColumn reports whether the item reads a column; a constant needs no grouping.
func hasColumn(item []viewTok) bool {
	return slices.ContainsFunc(item, func(t viewTok) bool { return t.kind == tokIdent })
}

// hasSelect reports whether the item holds a subquery, which is not checked.
func hasSelect(item []viewTok) bool {
	return slices.ContainsFunc(item, func(t viewTok) bool { return isWord(t, "select") })
}

func hasAggregate(item []viewTok) bool {
	for i, t := range item {
		if t.kind == tokWord && aggregateFuncs[strings.ToLower(t.text)] && i+1 < len(item) && item[i+1].text == "(" {
			return true
		}
	}
	return false
}
