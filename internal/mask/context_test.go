package mask

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// B-199: --mask-context derives the salt of a run from the salt and a name.

func withContext(t *testing.T, name string) *Salt {
	t.Helper()
	s, err := shapeSaltOf(t, shapeSalt).WithContext(name)
	if err != nil {
		t.Fatalf("WithContext(%q): %v", name, err)
	}
	return &s
}

func TestWithContextFormula(t *testing.T) {
	base := shapeSaltOf(t, shapeSalt)
	m := hmac.New(sha256.New, base.Bytes())
	m.Write([]byte("mysqldance/mask-context/v1\x00staging-a"))
	if got := withContext(t, "staging-a").Bytes(); !bytes.Equal(got, m.Sum(nil)) {
		t.Error("the derived salt is not HMAC-SHA256(salt, label NUL name)")
	}
	if bytes.Equal(withContext(t, "staging-a").Bytes(), withContext(t, "staging-b").Bytes()) {
		t.Error("two names gave one salt")
	}
	if bytes.Equal(withContext(t, "a").Bytes(), withContext(t, "A").Bytes()) {
		t.Error("the case of the name does not count")
	}
	if !bytes.Equal(withContext(t, "x").Bytes(), withContext(t, "x").Bytes()) {
		t.Error("the same name gave two salts")
	}
	if got := withContext(t, "staging-a").String(); got != "[salt]" {
		t.Errorf("the derived salt prints %q", got)
	}
}

func TestContextNameFormat(t *testing.T) {
	for _, bad := range []string{"", strings.Repeat("a", 65), "a b", "a.b", "é", "a\x00b", "a/b"} {
		if err := CheckContextName(bad); err == nil {
			t.Errorf("name %q was accepted", bad)
		}
		if _, err := shapeSaltOf(t, shapeSalt).WithContext(bad); err == nil {
			t.Errorf("WithContext accepted %q", bad)
		}
	}
	for _, ok := range []string{"a", "staging-a", "Prod_1", strings.Repeat("z", 64)} {
		if err := CheckContextName(ok); err != nil {
			t.Errorf("name %q refused: %v", ok, err)
		}
	}
}

// Every transform that uses a key gets it from the derived salt; one that takes
// a domain also gets the column into the key, one that takes none does not.
func TestContextKeyOfEveryTransform(t *testing.T) {
	reg := DefaultRegistry()
	none := shapeSaltOf(t, shapeSalt)
	a, b := withContext(t, "a"), withContext(t, "b")
	n := 0
	for _, name := range reg.Names() {
		tr, _ := reg.Lookup(name)
		if !tr.NeedsSalt {
			continue
		}
		n++
		k0, _ := keyOf(tr, none, "", "shop.t.c1")
		ka1, _ := keyOf(tr, a, "", "shop.t.c1")
		ka2, _ := keyOf(tr, a, "", "shop.t.c2")
		kb1, _ := keyOf(tr, b, "", "shop.t.c1")
		if bytes.Equal(k0, ka1) || bytes.Equal(ka1, kb1) {
			t.Errorf("%s: the context does not change the key", name)
		}
		if tr.NoDomain != bytes.Equal(ka1, ka2) {
			t.Errorf("%s: NoDomain is %v but two columns' keys equal = %v", name, tr.NoDomain, bytes.Equal(ka1, ka2))
		}
		// Without a context the column is not part of the key.
		k1, _ := keyOf(tr, none, "", "shop.t.c2")
		if !bytes.Equal(k0, k1) {
			t.Errorf("%s: without a context the column changed the key", name)
		}
		// A domain wins over the column: columns that share it share the key.
		d1, _ := keyOf(tr, a, "d", "shop.t.c1")
		d2, _ := keyOf(tr, a, "d", "shop.t.c2")
		if !tr.NoDomain && !bytes.Equal(d1, d2) {
			t.Errorf("%s: one domain gave two keys", name)
		}
	}
	if n < 5 {
		t.Fatalf("only %d transforms use a key", n)
	}
}

func runWith(t *testing.T, salt *Salt, rules, table, column, value string) string {
	t.Helper()
	cat := shapeCatalog()
	plan, err := resolveRules(t, cat, rules, salt)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var cols []sqlvalue.Column
	idx := -1
	for _, tb := range cat.Databases["shop"] {
		if tb.Name != table {
			continue
		}
		for i, c := range tb.Columns {
			cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
			if c.Name == column {
				idx = i
			}
		}
	}
	fn, err := plan.Table("shop", table, cols)
	if err != nil {
		t.Fatal(err)
	}
	row := make([]sqlvalue.Value, len(cols))
	for i, c := range cols {
		row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
	}
	row[idx] = sqlvalue.NewValue(cols[idx].TypeName, []byte(value), false)
	if err := fn(row); err != nil {
		t.Fatal(err)
	}
	return string(row[idx].Bytes())
}

func TestContextChangesOutputAndKeepsItDeterministic(t *testing.T) {
	const v = "ABCDEFGHIJKLMNOP-0123456789"
	rules := shapeRules("v")
	none := runWith(t, shapeSaltOf(t, shapeSalt), rules, "users", "v", v)
	a1 := runWith(t, withContext(t, "a"), rules, "users", "v", v)
	a2 := runWith(t, withContext(t, "a"), rules, "users", "v", v)
	b := runWith(t, withContext(t, "b"), rules, "users", "v", v)
	if a1 != a2 {
		t.Errorf("the same context gave %q and %q", a1, a2)
	}
	if a1 == b || a1 == none || b == none {
		t.Errorf("none, a and b gave %q, %q, %q: they must differ", none, a1, b)
	}
}

func TestContextColumnsWithoutDomainDiffer(t *testing.T) {
	const v = "ABCDEFGHIJKLMNOP-0123456789"
	rules := shapeRules("v", "w")
	s := withContext(t, "a")
	if runWith(t, s, rules, "users", "v", v) == runWith(t, s, rules, "users", "w", v) {
		t.Error("two columns without a domain gave one value under a context")
	}
	// As before B-199 without a context.
	n := shapeSaltOf(t, shapeSalt)
	if runWith(t, n, rules, "users", "v", v) != runWith(t, n, rules, "users", "w", v) {
		t.Error("without a context two columns without a domain differ")
	}
}

func TestContextForeignKeyNeedsADomain(t *testing.T) {
	s := withContext(t, "a")
	if _, err := resolveRules(t, fkCatalog(), fkRules(hks("parent", "code", "c"), hks("child", "pcode", "c")), s); err != nil {
		t.Errorf("same domain: %v", err)
	}
	for name, rules := range map[string]string{
		"both without a domain": fkRules(hks("parent", "code", ""), hks("child", "pcode", "")),
		"child only":            fkRules(hks("child", "pcode", "")),
	} {
		_, err := resolveRules(t, fkCatalog(), rules, s)
		if err == nil || !strings.Contains(err.Error(), "fk_code") || !strings.Contains(err.Error(), "domain") {
			t.Errorf("%s: err = %v, want one that names fk_code and the domain", name, err)
		}
	}
	// Without a context the same rules pass, as before.
	if _, err := resolveRules(t, fkCatalog(), fkRules(hks("parent", "code", ""), hks("child", "pcode", "")), shapeSaltOf(t, shapeSalt)); err != nil {
		t.Errorf("no context: %v", err)
	}
}

func TestPlanUsesKey(t *testing.T) {
	s := withContext(t, "a")
	plan, err := resolveRules(t, shapeCatalog(), shapeRules("v"), s)
	if err != nil || !plan.UsesKey() {
		t.Errorf("hash_keep_shape: err %v, UsesKey %v", err, plan != nil && plan.UsesKey())
	}
	plan, err = resolveRules(t, shapeCatalog(), fixedRule("v", "x"), s)
	if err != nil || plan.UsesKey() {
		t.Errorf("fixed: err %v, UsesKey true", err)
	}
}
