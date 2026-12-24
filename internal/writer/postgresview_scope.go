package writer

// Which table a column of a PostgreSQL view belongs to (design section 21.6).
// Only the tables and views of the outermost FROM of each SELECT are looked at.
// What is not understood is left unresolved, and the checks then judge the
// column by the names of the table columns alone.

// pgBranch is one SELECT of a view: the whole query, or one side of a UNION.
type pgBranch struct {
	Start, End int // the branch is sig[Start:End]
	// Tables maps a qualifier (the alias, else the table name) to the table of
	// the outermost FROM and its JOINs. The value is "" for a qualifier that
	// stands for no single table: a derived table, a table of another database,
	// or a name given twice. It is nil when the FROM is not understood.
	Tables map[string]string
}

// pgBranches splits the significant tokens of a view body at the UNIONs outside
// any parenthesis, and reads the tables of each branch.
func pgBranches(sig sigToks) []pgBranch {
	unions := depth0(sig, func(i int) bool { return isWord(sig[i], "union") })
	out := make([]pgBranch, 0, len(unions)+1)
	start := 0
	for _, end := range append(unions, len(sig)) {
		out = append(out, pgBranch{Start: start, End: end, Tables: pgFromTables(sig[start:end])})
		start = end + 1
	}
	return out
}

// pgSelects returns the ranges of the SELECTs of a view body, each sig[lo:hi]
// of the range {lo, hi}: the branches of its UNIONs without a leading ALL and
// without the parentheses around them, which may hold a UNION of their own.
// What follows a closing parenthesis (the ORDER BY or LIMIT of the whole UNION)
// is in no range.
func pgSelects(sig sigToks) [][2]int {
	var out [][2]int
	for _, b := range pgBranches(sig) {
		lo, hi := b.Start, b.End
		if lo < hi && isWord(sig[lo], "all") {
			lo++
		}
		if lo < hi && sig.op(lo, "(") {
			if end := matchingParen(sig[:hi], lo); end >= 0 {
				for _, r := range pgSelects(sig[lo+1 : end]) {
					out = append(out, [2]int{lo + 1 + r[0], lo + 1 + r[1]})
				}
				continue
			}
		}
		out = append(out, [2]int{lo, hi})
	}
	return out
}

// pgFromTables reads the tables of the FROM of one branch.
func pgFromTables(sig sigToks) map[string]string {
	// WITH would name tables that are not the database's.
	if len(sig) == 0 || !isWord(sig[0], "select") && !isWord(sig[0], "all") {
		return nil
	}
	froms := depth0(sig, func(i int) bool { return isWord(sig[i], "from") })
	if len(froms) == 0 {
		return nil
	}
	p := &pgFromParser{sig: sig, i: froms[0] + 1, tables: map[string]string{}}
	if !p.list() || p.i < len(sig) && !p.word(p.i, "where", "group", "having", "order", "limit") {
		return nil
	}
	return p.tables
}

// pgFromParser reads a table list as MySQL prints it, for example
// (`t` join `u` `x` on((...))) left join `v` on(...). Each method returns false
// on anything else.
type pgFromParser struct {
	sig    sigToks
	i      int
	tables map[string]string
}

func (p *pgFromParser) word(i int, words ...string) bool {
	t, ok := p.sig.at(i)
	if !ok {
		return false
	}
	for _, w := range words {
		if isWord(t, w) {
			return true
		}
	}
	return false
}

// name returns the identifier at i.
func (p *pgFromParser) name(i int) (string, bool) {
	t, ok := p.sig.at(i)
	if !ok || t.kind != tokIdent {
		return "", false
	}
	return unquoteIdent(t.text), true
}

// list reads table references separated by commas.
func (p *pgFromParser) list() bool {
	for p.joined() {
		if !p.sig.op(p.i, ",") {
			return true
		}
		p.i++
	}
	return false
}

// joined reads a table and what is joined to it.
func (p *pgFromParser) joined() bool {
	if !p.factor() {
		return false
	}
	for {
		switch {
		case p.word(p.i, "join"):
			p.i++
		case p.word(p.i, "inner", "cross") && p.word(p.i+1, "join"), p.word(p.i, "left") && p.word(p.i+1, "join"):
			p.i += 2
		case p.word(p.i, "left") && p.word(p.i+1, "outer") && p.word(p.i+2, "join"):
			p.i += 3
		default:
			return true
		}
		if !p.factor() {
			return false
		}
		// The condition is skipped as a whole: its commas separate no tables.
		if p.word(p.i, "on") {
			if !p.sig.op(p.i+1, "(") {
				return false
			}
			end := matchingParen(p.sig, p.i+1)
			if end < 0 {
				return false
			}
			p.i = end + 1
		}
	}
}

// factor reads a table name, a derived table or a list in parentheses.
func (p *pgFromParser) factor() bool {
	if p.sig.op(p.i, "(") {
		if p.word(p.i+1, "select") {
			end := matchingParen(p.sig, p.i)
			if end < 0 {
				return false
			}
			p.i = end + 1
			alias, ok := p.alias()
			if ok {
				p.add(alias, "")
			}
			return ok
		}
		p.i++
		if !p.list() || !p.sig.op(p.i, ")") {
			return false
		}
		p.i++
		return true
	}
	table, ok := p.name(p.i)
	if !ok {
		return false
	}
	p.i++
	qualifier := table
	if p.sig.op(p.i, ".") {
		// `db`.`table`: the table of this database is not the one meant.
		if qualifier, ok = p.name(p.i + 1); !ok {
			return false
		}
		table = ""
		p.i += 2
	}
	if alias, ok := p.alias(); ok {
		qualifier = alias
	}
	p.add(qualifier, table)
	return true
}

// alias reads an alias, with or without AS, if there is one.
func (p *pgFromParser) alias() (string, bool) {
	i := p.i
	if p.word(i, "as") {
		i++
	}
	name, ok := p.name(i)
	if ok {
		p.i = i + 1
	}
	return name, ok
}

func (p *pgFromParser) add(qualifier, table string) {
	if _, twice := p.tables[qualifier]; twice {
		table = ""
	}
	p.tables[qualifier] = table
}

// isSubquery reports whether the tokens inside a parenthesis are a query: they
// start with SELECT, or are a UNION, whose first side may be in parentheses of
// its own.
func isSubquery(inner sigToks) bool {
	if len(inner) > 0 && isWord(inner[0], "select") {
		return true
	}
	return len(depth0(inner, func(i int) bool { return isWord(inner[i], "union") })) > 0
}

// sigIndex returns the significant tokens of toks, and at[i], the index in toks
// of sig[i].
func sigIndex(toks []viewTok) (sig sigToks, at []int) {
	for i, t := range toks {
		if t.kind != tokSpace {
			sig = append(sig, t)
			at = append(at, i)
		}
	}
	return sig, at
}

// resolvePGColumns finds the columns written `qualifier`.`column` whose table
// is known, keyed by the column's token in toks. A column inside a subquery is
// not resolved, also when its qualifier is a table of the outer query.
func resolvePGColumns(toks []viewTok, env *pgViewEnv) map[*viewTok]pgColumn {
	sig, at := sigIndex(toks)
	out := map[*viewTok]pgColumn{}
	for _, b := range pgBranches(sig) {
		for i := b.Start; i < b.End; i++ {
			if sig.op(i, "(") {
				end := matchingParen(sig, i)
				if end < 0 {
					break
				}
				if isSubquery(sig[i+1 : end]) {
					i = end
					continue
				}
			}
			if sig[i].kind != tokIdent || !sig.op(i+1, ".") || sig.op(i-1, ".") || sig.op(i+3, ".") {
				continue
			}
			col, ok := sig.at(i + 2)
			if !ok || col.kind != tokIdent {
				continue
			}
			table := b.Tables[unquoteIdent(sig[i].text)]
			if table == "" {
				continue
			}
			columns, ok := env.Tables[table]
			if !ok {
				columns = env.Views[table] // a view and a table cannot share a name
			}
			if c, ok := columns[unquoteIdent(col.text)]; ok {
				out[&toks[at[i+2]]] = c
			}
		}
	}
	return out
}
