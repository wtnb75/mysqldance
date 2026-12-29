package writer

// Which table a column of a PostgreSQL view belongs to (design section 21.6).
// Only the tables and views of the outermost FROM of each SELECT are looked at.
// What is not understood is left unresolved, and the checks then judge the
// column by the names of the table columns alone.

// pgBranch is one SELECT of a view: the whole query, or one side of a UNION,
// without the parentheses around it.
type pgBranch struct {
	Start, End int // the branch is sig[Start:End]
	// Tables maps a qualifier (the alias, else the table name) to the table of
	// the outermost FROM and its JOINs. The value is "" for a qualifier that
	// stands for no single table: a derived table, a table of another database,
	// or a name given twice. It is nil when the FROM is not understood.
	Tables map[string]string
	// Derived maps the alias of a derived table to the token range inside its
	// parentheses, relative to Start of the branch.
	Derived map[string][2]int
}

// pgSelects returns the SELECTs of a view body and reads the tables of each:
// the sides of its UNIONs without a leading ALL and without the parentheses
// around them, which may hold a UNION of their own. What follows a closing
// parenthesis (the ORDER BY or LIMIT of the whole UNION) is in none of them.
func pgSelects(sig sigToks) []pgBranch {
	unions := depth0(sig, func(i int) bool { return isWord(sig[i], "union") })
	var out []pgBranch
	start := 0
	for _, hi := range append(unions, len(sig)) {
		lo := start
		start = hi + 1
		if lo < hi && isWord(sig[lo], "all") {
			lo++
		}
		if lo < hi && sig.op(lo, "(") {
			if end := matchingParen(sig[:hi], lo); end >= 0 {
				for _, b := range pgSelects(sig[lo+1 : end]) {
					b.Start, b.End = lo+1+b.Start, lo+1+b.End
					out = append(out, b)
				}
				continue
			}
		}
		tables, derived := pgFromTablesWithDerived(sig[lo:hi])
		out = append(out, pgBranch{Start: lo, End: hi, Tables: tables, Derived: derived})
	}
	return out
}

// pgFromTables reads the tables of the FROM of one branch.
func pgFromTables(sig sigToks) map[string]string {
	tables, _ := pgFromTablesWithDerived(sig)
	return tables
}

// pgFromTablesWithDerived reads the tables and the derived tables of the FROM
// of one branch.
func pgFromTablesWithDerived(sig sigToks) (map[string]string, map[string][2]int) {
	// WITH would name tables that are not the database's.
	if len(sig) == 0 || !isWord(sig[0], "select") && !isWord(sig[0], "all") {
		return nil, nil
	}
	froms := depth0(sig, func(i int) bool { return isWord(sig[i], "from") })
	if len(froms) == 0 {
		return nil, nil
	}
	p := &pgFromParser{sig: sig, i: froms[0] + 1, tables: map[string]string{}, derived: map[string][2]int{}}
	if !p.list() || p.i < len(sig) && !p.word(p.i, "where", "group", "having", "order", "limit") {
		return nil, nil
	}
	return p.tables, p.derived
}

// pgFromParser reads a table list as MySQL prints it, for example
// (`t` join `u` `x` on((...))) left join `v` on(...). Each method returns false
// on anything else.
type pgFromParser struct {
	sig     sigToks
	i       int
	tables  map[string]string
	derived map[string][2]int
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
		open := p.i
		end := matchingParen(p.sig, p.i)
		if end < 0 {
			return false
		}
		// Not only a SELECT: the first side of a UNION may be in parentheses.
		if isSubquery(p.sig[p.i+1 : end]) {
			p.i = end + 1
			alias, ok := p.alias()
			if ok {
				p.addDerived(alias, open+1, end)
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
		delete(p.derived, qualifier)
	}
	p.tables[qualifier] = table
}

func (p *pgFromParser) addDerived(alias string, start, end int) {
	if _, twice := p.tables[alias]; twice {
		p.tables[alias] = ""
		delete(p.derived, alias)
		return
	}
	p.tables[alias] = ""
	p.derived[alias] = [2]int{start, end}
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
// not resolved, also when its qualifier is a table of the outer query. A
// derived table's boolean output columns are resolved too.
func resolvePGColumns(toks []viewTok, env *pgViewEnv) map[*viewTok]pgColumn {
	out := map[*viewTok]pgColumn{}
	resolvePGColumnsInto(toks, env, out)
	return out
}

func resolvePGColumnsInto(toks []viewTok, env *pgViewEnv, out map[*viewTok]pgColumn) {
	sig, at := sigIndex(toks)
	for _, b := range pgSelects(sig) {
		derived := map[string]map[string]pgColumn{}
		for alias, r := range b.Derived {
			start, end := b.Start+r[0], b.Start+r[1]
			if start >= end {
				continue
			}
			inner := toks[at[start] : at[end-1]+1]
			resolvePGColumnsInto(inner, env, out)
			derived[alias] = pgBooleanColumns(inner, out, env)
		}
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
			table, known := b.Tables[unquoteIdent(sig[i].text)]
			if !known {
				continue
			}
			var columns map[string]pgColumn
			if table != "" {
				var found bool
				if columns, found = env.Tables[table]; !found {
					columns = env.Views[table] // a view and a table cannot share a name
				}
			} else {
				columns = derived[unquoteIdent(sig[i].text)]
			}
			if c, ok := columns[unquoteIdent(col.text)]; ok {
				out[&toks[at[i+2]]] = c
			}
		}
	}
}
