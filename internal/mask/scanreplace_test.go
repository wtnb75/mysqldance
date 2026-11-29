package mask

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"mysqldance/internal/sqlvalue"
)

// srRules is a rule file that gives column of shop.users the scan_replace
// transform with the argument lines in args (already indented by four spaces).
func srRules(column string, args ...string) string {
	return "version: 1\nrules:\n  shop.users." + column + ":\n    use: scan_replace\n" + strings.Join(args, "\n") + "\n"
}

// srLoad writes the rule file (and the files of the map, by name) into a new
// directory, loads the rules from there and resolves them.
func srLoad(t *testing.T, rules string, files map[string]string, salt *Salt) (*Plan, error) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(path, []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := DefaultRegistry()
	r, err := Load(path, reg)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return r.Resolve(shapeCatalog(), reg, salt)
}

// srRun applies the plan to one value of the column; the other columns hold "0".
func srRun(t *testing.T, plan *Plan, column string) func(*string) (*string, error) {
	t.Helper()
	var cols []sqlvalue.Column
	idx := -1
	for i, c := range shapeCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == column {
			idx = i
		}
	}
	fn, err := plan.Table("shop", "users", cols)
	if err != nil {
		t.Fatal(err)
	}
	return func(s *string) (*string, error) {
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
		}
		if s == nil {
			row[idx] = sqlvalue.NewValue(cols[idx].TypeName, nil, true)
		} else {
			row[idx] = sqlvalue.NewValue(cols[idx].TypeName, []byte(*s), false)
		}
		if err := fn(row); err != nil {
			return nil, err
		}
		if row[idx].IsNull() {
			return nil, nil
		}
		out := string(row[idx].Bytes())
		return &out, nil
	}
}

// srOne masks value in a column with the rule and returns the result.
func srOne(t *testing.T, plan *Plan, column, value string) string {
	t.Helper()
	out, err := srRun(t, plan, column)(&value)
	if err != nil {
		t.Fatal(err)
	}
	return *out
}

// srShape is what scan_replace writes for a range of the text: hash_keep_shape's
// way of shaping it, with the key of scan_replace.
func srShape(t *testing.T, salt, text string) string {
	t.Helper()
	key := DeriveKey(*shapeSaltOf(t, salt), "scan_replace", 1)
	out, err := newShapePool(key).Get().(*shapeState).shape([]byte(text), true)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func srPlan(t *testing.T, column string, args ...string) *Plan {
	t.Helper()
	plan, err := srLoad(t, srRules(column, args...), nil, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return plan
}

func TestScanReplaceIsRegistered(t *testing.T) {
	tr, ok := DefaultRegistry().Lookup("scan_replace")
	if !ok {
		t.Fatal("scan_replace is not registered")
	}
	if tr.Version != 1 || !tr.NeedsSalt || !tr.BreaksKeys || !tr.UniqueChecked || !tr.NoDomain {
		t.Errorf("transform = %+v", tr)
	}
}

func TestScanReplaceChangesOnlyTheSecret(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	in := "contact: alice@example.com, thanks"
	got := srOne(t, plan, "v", in)
	want := "contact: " + srShape(t, shapeSalt, "alice@example.com") + ", thanks"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got == in || len(got) != len(in) {
		t.Errorf("got %q for %q", got, in)
	}
}

func TestScanReplaceReplacesTheSecretGroupOnly(t *testing.T) {
	// The pii phone rule matches the characters around the number too; only the
	// number (the group) is replaced.
	plan := srPlan(t, "v", "    builtin: [pii]")
	got := srOne(t, plan, "v", "tel 03-1234-5678 now")
	want := "tel " + srShape(t, shapeSalt, "03-1234-5678") + " now"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScanReplaceSameValueSameOutput(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	a := srOne(t, plan, "v", "mail bob@example.com please")
	b := srOne(t, plan, "v", "bob@example.com")
	if !strings.Contains(a, b) {
		t.Errorf("the same address gave %q and %q", a, b)
	}
	// Another column, another table row: the key is the transform's, not the column's.
	plan2 := srPlan(t, "t", "    builtin: [pii]")
	if c := srOne(t, plan2, "t", "bob@example.com"); c != b {
		t.Errorf("column t gave %q, column v gave %q", c, b)
	}
	// Another salt gives another value.
	other, err := srLoad(t, srRules("v", "    builtin: [pii]"), nil, shapeSaltOf(t, shapeSalt+"x"))
	if err != nil {
		t.Fatal(err)
	}
	if c := srOne(t, other, "v", "bob@example.com"); c == b {
		t.Errorf("another salt gave the same value %q", c)
	}
}

func TestScanReplaceNullEmptyAndNoMatch(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	run := srRun(t, plan, "v")
	if out, err := run(nil); err != nil || out != nil {
		t.Errorf("NULL: out = %v, err = %v", out, err)
	}
	for _, s := range []string{"", "nothing to see here", "日本語の文章"} {
		out, err := run(&s)
		if err != nil || *out != s {
			t.Errorf("%q: out = %v, err = %v", s, out, err)
		}
	}
}

func TestScanReplaceOverlappingAndAdjacentMatchesAreOneRange(t *testing.T) {
	config := `
[[rules]]
id = "a"
regex = '''abcdef'''
[[rules]]
id = "b"
regex = '''defghi'''
[[rules]]
id = "c"
regex = '''XYZ'''
[[rules]]
id = "d"
regex = '''123'''
`
	plan, err := srLoad(t, srRules("v", "    config: rules.toml"), map[string]string{"rules.toml": config}, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	// abcdef and defghi overlap; XYZ and 123 touch.
	got := srOne(t, plan, "v", "-abcdefghi-XYZ123-")
	want := "-" + srShape(t, shapeSalt, "abcdefghi") + "-" + srShape(t, shapeSalt, "XYZ123") + "-"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScanReplacePathOnlyRuleReplacesTheWholeValue(t *testing.T) {
	config := `
[[rules]]
id = "whole"
path = '''shop\.users\.v'''
`
	plan, err := srLoad(t, srRules("v", "    config: rules.toml"), map[string]string{"rules.toml": config}, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	got := srOne(t, plan, "v", "any free text, 123")
	if want := srShape(t, shapeSalt, "any free text, 123"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// The same rule does not reach another column.
	plan2, err := srLoad(t, srRules("t", "    config: rules.toml"), map[string]string{"rules.toml": config}, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	if got := srOne(t, plan2, "t", "any free text"); got != "any free text" {
		t.Errorf("another column was changed: %q", got)
	}
}

func TestScanReplaceAllowlistWorksAsInScan(t *testing.T) {
	config := `
[allowlist]
regexes = ['''.*@example\.org''']
[[rules]]
id = "mail"
regex = '''[a-z]+@[a-z.]+'''
`
	plan, err := srLoad(t, srRules("v", "    config: rules.toml"), map[string]string{"rules.toml": config}, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	got := srOne(t, plan, "v", "a@example.org b@example.com")
	want := "a@example.org " + srShape(t, shapeSalt, "b@example.com")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScanReplaceArgumentErrors(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	cases := []struct {
		name, rules, want string
		files             map[string]string
	}{
		{"neither", srRules("v"), "config", nil},
		{"both", srRules("v", "    config: rules.toml", "    builtin: [pii]"), "not both", map[string]string{"rules.toml": "[[rules]]\nid='x'\nregex='''a'''\n"}},
		{"unknown builtin", srRules("v", "    builtin: [nosuch]"), "nosuch", nil},
		{"empty builtin", srRules("v", "    builtin: []"), "config", nil},
		{"missing file", srRules("v", "    config: nope.toml"), "nope.toml", nil},
		{"bad config", srRules("v", "    config: rules.toml"), "rules.toml", map[string]string{"rules.toml": "[[rules]]\nbogus = 1\n"}},
		{"domain", srRules("v", "    builtin: [pii]", "    domain: d"), "domain", nil},
		{"wrong type of column", srRules("n", "    builtin: [pii]"), "does not apply", nil},
		{"blob", srRules("b", "    builtin: [pii]"), "does not apply", nil},
	}
	for _, c := range cases {
		_, err := srLoad(t, c.rules, c.files, salt)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := srLoad(t, srRules("v", "    builtin: [pii]"), nil, nil); err == nil || !strings.Contains(err.Error(), "needs a salt") {
		t.Errorf("no salt: err = %v", err)
	}
}

func TestScanReplaceArgumentTypesAreChecked(t *testing.T) {
	reg := DefaultRegistry()
	for _, args := range []string{"    config: 5", "    config: [a]", "    builtin: pii", "    builtin: [1]"} {
		if _, err := Parse([]byte(srRules("v", args)), reg); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

func TestScanReplaceColumns(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	// code is on a unique index (B-168 checks the rows) and id is the primary key.
	for _, c := range []string{"v", "t", "u3", "l1", "code", "id"} {
		if _, err := srLoad(t, srRules(c, "    builtin: [pii]"), nil, salt); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
}

func TestScanReplaceUniqueColumnIsChecked(t *testing.T) {
	plan := srPlan(t, "code", "    builtin: [pii]")
	var cols []sqlvalue.Column
	for _, c := range shapeCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
	}
	checks, err := plan.Uniques("shop", "users", cols)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) == 0 {
		t.Error("the unique index on the column is not checked")
	}
}

func TestScanReplaceInvalidUTF8(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	in := "ab\xffcdSECRETVALUE a@b.cc"
	_, err := srRun(t, plan, "v")(&in)
	if err == nil {
		t.Fatal("an invalid value was accepted")
	}
	for _, s := range []string{"SECRETVALUE", "a@b.cc"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("the error shows the value: %v", err)
		}
	}
	if !strings.Contains(err.Error(), `"v"`) {
		t.Errorf("the error does not name the column: %v", err)
	}
}

func TestScanReplaceCharacterSet(t *testing.T) {
	plan := srPlan(t, "l1", "    builtin: [pii]")
	run := srRun(t, plan, "l1")
	ok := "plain ASCII a@b.cc"
	if out, err := run(&ok); err != nil || *out == ok {
		t.Errorf("ASCII in latin1: out = %v, err = %v", out, err)
	}
	// A non-ASCII character that is replaced cannot be written back to latin1.
	bad := "caféSECRETVALUE"
	config := "[[rules]]\nid='x'\nregex='''café[A-Z]+'''\n"
	plan2, err := srLoad(t, srRules("l1", "    config: rules.toml"), map[string]string{"rules.toml": config}, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	_, err = srRun(t, plan2, "l1")(&bad)
	if err == nil || strings.Contains(err.Error(), "SECRETVALUE") || !strings.Contains(err.Error(), "latin1") {
		t.Errorf("err = %v", err)
	}
	u3 := srPlan(t, "u3", "    builtin: [pii]")
	for _, r := range srOne(t, u3, "u3", "日本語 a@b.cc é") {
		if utf8.RuneLen(r) > 3 {
			t.Errorf("a utf8mb3 column got %q", r)
		}
	}
}

func TestScanReplaceKeepsMultibyteLength(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	in := "連絡先は alice@example.com です。"
	got := srOne(t, plan, "v", in)
	if len(got) != len(in) || utf8.RuneCountInString(got) != utf8.RuneCountInString(in) {
		t.Errorf("length changed: %q -> %q", in, got)
	}
	if !strings.HasPrefix(got, "連絡先は ") || !strings.HasSuffix(got, " です。") {
		t.Errorf("the text around the address changed: %q", got)
	}
}

func TestScanReplaceUsageCountsReplacedRows(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	run := srRun(t, plan, "v")
	for _, v := range []*string{new("a@b.cc"), new("no match"), nil, new("x c@d.ee y"), new("")} {
		if _, err := run(v); err != nil {
			t.Fatal(err)
		}
	}
	var got *RuleUsage
	for _, u := range plan.Usage() {
		if u.Column == "v" {
			got = &u
		}
	}
	if got == nil || got.Use != "scan_replace" || got.Hits != 2 || got.Rows != 5 {
		t.Errorf("usage = %+v", got)
	}
}

// A column with scan_replace is not covered (B-179): the rule replaces what the
// rules find, and a finding it let through is still in the output.
func TestScanReplaceDoesNotCover(t *testing.T) {
	reg := DefaultRegistry()
	r, err := Parse([]byte(srRules("v", "    builtin: [pii]")+"  shop.users.t:\n    use: fixed\n    value: x\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	cov, err := r.Coverage(shapeCatalog(), reg)
	if err != nil {
		t.Fatal(err)
	}
	if cov.Masked("shop", "users", "v", "") {
		t.Error("a column with scan_replace counts as masked")
	}
	if !cov.Masked("shop", "users", "t", "") {
		t.Error("a column with fixed does not count as masked")
	}
}

func TestScanReplaceIsSafeForConcurrentUse(t *testing.T) {
	plan := srPlan(t, "v", "    builtin: [pii]")
	run := srRun(t, plan, "v")
	in := "mail alice@example.com or 03-1234-5678"
	want, err := run(&in)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for range 8 {
		wg.Go(func() {
			for range 200 {
				got, err := run(&in)
				if err != nil || *got != *want {
					errs <- "concurrent run gave a different result"
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}
