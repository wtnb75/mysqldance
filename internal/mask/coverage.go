package mask

import "fmt"

// Coverage tells whether a dump with the rules would mask what a scan found
// (B-179). It is a check of the rules, not of an output: it reads no row.
type Coverage struct {
	cat Catalog
	// whole holds the columns with a transform on the whole value, and paths the
	// JSON columns with a transform on some paths, by Catalog.normKey.
	whole map[string]bool
	paths map[string][]pathRule
}

// Coverage checks every rule against the catalog, as a dump does (see Resolve; no
// salt is needed, as no row is read), and returns what the rules cover. Unlike
// QuasiTables it does not need a column marked quasi.
func (r *Rules) Coverage(cat Catalog, reg *Registry) (*Coverage, error) {
	// Nothing is transformed here; the empty salt only lets a rule that needs one
	// be checked, as in QuasiTables.
	if _, err := r.Resolve(cat, reg, &Salt{}); err != nil {
		return nil, err
	}
	c := &Coverage{cat: cat, whole: map[string]bool{}, paths: map[string][]pathRule{}}
	// A derive rule is looked at after the others: it covers its column when the
	// column it reads is covered (B-187). A hash does not: an unsalted hash of a value
	// that is not masked can be found again by trying the likely values.
	type derivedEntry struct {
		key, db, table string
		rule           Rule
	}
	var derived []derivedEntry
	for _, e := range r.Entries {
		if e.Key.Column == Wildcard {
			continue // DB.TABLE.* is keep only: it changes nothing
		}
		dbName, tbl, err := cat.lookupTable(e.Key)
		if err != nil {
			// Resolve accepted the rules, so this is a bug; never drop a rule silently.
			return nil, fmt.Errorf("rule %s: %w", e.Spec, err)
		}
		key := cat.normKey(dbName, tbl.Name, e.Key.Column)
		if len(e.Rule.Paths) == 0 {
			if t, ok := reg.Lookup(e.Rule.Use); ok && t.Derived {
				derived = append(derived, derivedEntry{key: key, rule: e.Rule, db: dbName, table: tbl.Name})
				continue
			}
			if transforms(e.Rule, reg) {
				c.whole[key] = true
			}
			continue
		}
		for _, p := range e.Rule.Paths {
			if !transforms(p.Rule, reg) {
				continue
			}
			steps, err := parseJSONPath(p.Path)
			if err != nil {
				return nil, fmt.Errorf("rule %s: path %q: %w", e.Spec, p.Path, err)
			}
			c.paths[key] = append(c.paths[key], pathRule{steps: steps, container: p.Rule.Use == nullifyTransform.Name})
		}
	}
	for _, d := range derived {
		from, _ := d.rule.Args["from"].(string)
		if c.whole[cat.normKey(d.db, d.table, from)] {
			c.whole[d.key] = true
		}
	}
	return c, nil
}

// transforms reports whether the rule changes a value: it names a transform that
// is not keep. A rule with only quasi names none.
func transforms(r Rule, reg *Registry) bool {
	if r.Use == "" {
		return false
	}
	t, ok := reg.Lookup(r.Use)
	// A partial transform (scan_replace) changes only what it finds, so it is not a
	// cover: what no rule describes is still in the output (B-188).
	return ok && !t.NoChange && !t.Partial
}

// Masked reports whether a finding is covered. path is "" for a column that is
// not JSON (or a value of a JSON column that is not JSON), the path in the form
// the scan reports ("$.a.b[*]") for a JSON column, and "*" for the findings beyond
// the limit of paths. A transform on the whole column covers every finding of it.
// Otherwise a JSON finding is covered when a path rule that has a transform is the
// same path or an ancestor of it, with [*] and [n] compared as in the overlap
// check of the rules. keep, a rule with only quasi and DB.TABLE.* never cover.
func (c *Coverage) Masked(db, table, column, path string) bool {
	dbName, _, ok := c.cat.database(db)
	if !ok {
		return false
	}
	key := c.cat.normKey(dbName, table, column)
	if c.whole[key] {
		return true
	}
	rules := c.paths[key]
	// The paths folded into UnboundedPath are not kept (B-178), so that finding is
	// never covered by path rules (B-179, review ledger R-251).
	if len(rules) == 0 || path == "" || path == UnboundedPath {
		return false
	}
	steps, err := parseJSONPath(path)
	if err != nil {
		return false
	}
	for _, rule := range rules {
		// Below its path a rule meets an object or an array, which only nullify
		// replaces (fixed and the hashes refuse it, and the dump fails): so a rule
		// covers a deeper finding only when it is nullify.
		if covers(rule.steps, steps) && (rule.container || len(rule.steps) == len(steps)) {
			return true
		}
	}
	return false
}

// pathRule is a path rule that has a transform; container is true when the
// transform can replace an object or an array (nullify).
type pathRule struct {
	steps     []pathStep
	container bool
}

// covers reports whether the rule path is the finding's path or an ancestor of it,
// at every step. It is not symmetric, unlike pathsOverlap: a rule on [0] does not
// cover the finding [*] (it stands for every element, and a dump masks only the
// first), while a rule on [*] covers [n].
func covers(rule, finding []pathStep) bool {
	if len(rule) > len(finding) {
		return false
	}
	for i, r := range rule {
		f := finding[i]
		switch {
		case r.kind == stepWildcard:
			if f.kind == stepKey {
				return false
			}
		case f.kind == stepWildcard || !stepsCompatible(r, f):
			return false
		}
	}
	return true
}

// UnboundedPath is the path of the findings beyond the limit of paths (see scanrun).
const UnboundedPath = "*"
