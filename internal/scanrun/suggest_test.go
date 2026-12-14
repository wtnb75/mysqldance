package scanrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

func col(name, typ string) mask.CatalogColumn {
	return mask.CatalogColumn{Name: name, TypeName: typ, DataType: strings.ToLower(typ), Nullable: true}
}

func suggestCatalog() mask.Catalog {
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{
		"shop": {
			{
				Name: "users",
				Columns: []mask.CatalogColumn{
					col("id", "INT"), col("email", "VARCHAR"), col("phone", "VARCHAR"), col("memo", "TEXT"),
					col("birthday", "VARCHAR"), col("profile", "JSON"), col("code", "VARCHAR"), col("age", "INT"),
					col("token", "VARCHAR"), col("a.b", "VARCHAR"),
				},
				OrderBy: []string{"id"},
				Indexes: []mask.CatalogIndex{
					{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
					{Name: "uq_code", Unique: true, Columns: []string{"code"}},
				},
			},
			{
				// cust references users.phone, so neither side can be given a rule on its own.
				Name:    "orders",
				Columns: []mask.CatalogColumn{col("oid", "INT"), col("cust", "VARCHAR")},
				OrderBy: []string{"oid"},
				Indexes: []mask.CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"oid"}}},
				ForeignKeys: []mask.CatalogFK{
					{Name: "fk_cust", Columns: []string{"cust"}, RefDB: "shop", RefTable: "users", RefColumns: []string{"phone"}},
				},
			},
		},
	}}
}

func f(table, column, path, rule string) Finding {
	return Finding{DB: "shop", Table: table, Column: column, Path: path, Rule: rule, Rows: 1, Scanned: 2}
}

// parseDraft reads a draft as --mask-rules would and checks it against the catalog.
func parseDraft(t *testing.T, draft []byte, cat mask.Catalog, reg *mask.Registry) *mask.Rules {
	t.Helper()
	rules, err := mask.Parse(draft, reg)
	if err != nil {
		t.Fatalf("the draft does not parse: %v\n%s", err, draft)
	}
	if err := rules.Validate(cat, reg); err != nil && !strings.Contains(err.Error(), "salt") {
		t.Fatalf("the draft does not validate: %v\n%s", err, draft)
	}
	if _, err := rules.Resolve(cat, reg, &mask.Salt{}); err != nil {
		t.Fatalf("the draft does not resolve: %v\n%s", err, draft)
	}
	return rules
}

func TestSuggestChoosesTransformsFromRules(t *testing.T) {
	cat := suggestCatalog()
	reg := mask.DefaultRegistry()
	findings := []Finding{
		f("users", "email", "", "pii-email"),
		f("users", "phone", "", "pii-phone-jp"),
		f("users", "memo", "", "pii-column-freetext"),
		f("users", "memo", "", "pii-phone-jp"), // scan_replace wins over hash_keep_shape
		f("users", "birthday", "", "pii-column-birth"),
		f("users", "token", "", "generic-api-key"),
		f("users", "age", "", "pii-phone-jp"),   // INT: a hash does not apply
		f("users", "code", "", "pii-ipv4"),      // a unique key: hash_keep_shape checks it
		f("orders", "cust", "", "pii-phone-jp"), // the child of a foreign key
		f("users", "id", "", "pii-credit-card"), // the key of the rows
		f("users", "a.b", "", "pii-email"),      // not writable as DB.TABLE.COLUMN
	}
	draft, err := Suggest(findings, cat, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := string(draft)
	for _, want := range []string{
		"# A DRAFT of masking rules",
		"version: 1\nrules:\n",
		"  \"shop.users.email\":\n    use: hash_email\n",
		"  # shop.users.phone: ",
		"  \"shop.users.memo\":\n    use: scan_replace\n    builtin: [pii]\n",
		"  # shop.users.birthday: pii-column-birth was found; choose a transform\n",
		"  # shop.users.token: generic-api-key was found; choose a transform\n",
		"  # shop.users.age: ",
		"  # shop.orders.cust: ",
		"  \"shop.users.code\":\n    use: hash_keep_shape\n",
		"  # shop.users.id: ",
		"  # shop.users.a.b: the name cannot be written",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the draft lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"\"shop.users.birthday\"", "\"shop.users.token\"", "\"shop.users.age\"", "\"shop.users.id\"", "\"shop.users.a.b\""} {
		if strings.Contains(got, bad) {
			t.Errorf("the draft has a rule for %s:\n%s", bad, got)
		}
	}
	// What the draft writes as rules is a valid rule file.
	rules := parseDraft(t, draft, cat, reg)
	if len(rules.Entries) != 3 {
		t.Errorf("rules = %d, want 3 (code, email, memo):\n%s", len(rules.Entries), got)
	}
	// The same findings, in another order, give the same bytes.
	rev := make([]Finding, len(findings))
	for i, x := range findings {
		rev[len(findings)-1-i] = x
	}
	again, err := Suggest(rev, cat, nil)
	if err != nil || string(again) != got {
		t.Errorf("the draft is not deterministic (%v):\n%s\n%s", err, got, again)
	}
}

func TestSuggestJSONPaths(t *testing.T) {
	cat := suggestCatalog()
	reg := mask.DefaultRegistry()
	findings := []Finding{
		f("users", "profile", "", "pii-column-email"), // the whole value
		f("users", "profile", "$.mail", "pii-email"),  // hash_email is not usable below a path
		f("users", "profile", "$.note", "pii-column-freetext"),
		f("users", "profile", "$.tel[*]", "pii-phone-jp"),
		f("users", "profile", "$.x", "custom-rule"),
		f("users", "profile", "*", "pii-ipv4"),
	}
	draft, err := Suggest(findings, cat, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := string(draft)
	for _, want := range []string{
		"  \"shop.users.profile\":\n    paths:\n      \"$.mail\":\n        use: hash_keep_shape\n      \"$.tel[*]\":\n        use: hash_keep_shape\n",
		"  # shop.users.profile $.note: pii-column-freetext was found; scan_replace cannot be used on a JSON path",
		"  # shop.users.profile $.x: custom-rule was found; choose a transform",
		"  # shop.users.profile: pii-column-email was found in the whole value or in more than 100 paths; decide for the whole column",
		"  # shop.users.profile: pii-ipv4 was found in the whole value or in more than 100 paths; decide for the whole column",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the draft lacks %q:\n%s", want, got)
		}
	}
	rules := parseDraft(t, draft, cat, reg)
	if len(rules.Entries) != 1 || len(rules.Entries[0].Rule.Paths) != 2 {
		t.Errorf("entries = %+v", rules.Entries)
	}
}

func TestSuggestJSONOverlappingPathsKeepsTheFirst(t *testing.T) {
	cat := suggestCatalog()
	draft, err := Suggest([]Finding{
		f("users", "profile", "$.a", "pii-email"),
		f("users", "profile", "$.a.b", "pii-email"),
	}, cat, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := string(draft)
	if !strings.Contains(got, "\"$.a\":") || strings.Contains(got, "      \"$.a.b\":\n") || !strings.Contains(got, "  # shop.users.profile $.a.b: ") {
		t.Errorf("overlapping paths:\n%s", got)
	}
	parseDraft(t, draft, cat, mask.DefaultRegistry())
}

func TestSuggestWithMaskRules(t *testing.T) {
	cat := suggestCatalog()
	reg := mask.DefaultRegistry()
	existing, err := mask.Parse([]byte("version: 1\nrules:\n  shop.users.email:\n    use: hash_email\n  shop.users.phone:\n    use: keep\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	cov, err := existing.Coverage(cat, reg)
	if err != nil {
		t.Fatal(err)
	}
	findings := []Finding{
		f("users", "email", "", "pii-email"), // masked: left out
		f("users", "phone", "", "pii-phone-jp"),
		f("users", "memo", "", "pii-column-freetext"),
	}
	Mark(findings, cov)
	draft, err := Suggest(findings, cat, existing)
	if err != nil {
		t.Fatal(err)
	}
	got := string(draft)
	if strings.Contains(got, "email") {
		t.Errorf("a masked column is in the draft:\n%s", got)
	}
	if !strings.Contains(got, "  # shop.users.phone: ") || strings.Contains(got, "\"shop.users.phone\"") {
		t.Errorf("a column with a rule of its own (keep) must be a comment:\n%s", got)
	}
	if !strings.Contains(got, "\"shop.users.memo\":\n    use: scan_replace") {
		t.Errorf("memo:\n%s", got)
	}
	// The draft together with the rules of the user is valid.
	rules := parseDraft(t, draft, cat, reg)
	all := &mask.Rules{Entries: append(append([]mask.Entry(nil), existing.Entries...), rules.Entries...)}
	if _, err := all.Resolve(cat, reg, &mask.Salt{}); err != nil {
		t.Errorf("the rules and the draft together: %v", err)
	}
}

func TestSuggestWithoutFindings(t *testing.T) {
	draft, err := Suggest(nil, suggestCatalog(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(draft), "version: 1\nrules: {}\n") {
		t.Errorf("draft = %q", draft)
	}
	parseDraft(t, draft, suggestCatalog(), mask.DefaultRegistry())
}

func TestSuggestHoldsNoValueOrPosition(t *testing.T) {
	fs := f("users", "email", "", "pii-email")
	fs.Rows, fs.Scanned = 12345, 67890
	draft, err := Suggest([]Finding{fs}, suggestCatalog(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(draft), "12345") || strings.Contains(string(draft), "67890") {
		t.Errorf("the draft holds a count:\n%s", draft)
	}
}

func TestWriteSuggestFileDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draft.yml")
	if err := WriteSuggestFile(path, []byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteSuggestFile(path, []byte("two\n")); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("an existing file: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "one\n" {
		t.Errorf("file = %q, %v", data, err)
	}
}

func TestSuggestInvalidUTF8NameIsAComment(t *testing.T) {
	cat := suggestCatalog()
	draft, err := Suggest([]Finding{f("users", "bad\xffname", "", "email")}, cat, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(draft), "not valid UTF-8") || strings.Contains(string(draft), "use:") {
		t.Fatalf("want a comment only:\n%s", draft)
	}
}

func TestWriteSuggestFileIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.yml")
	if err := WriteSuggestFile(path, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("mode %v, err %v", st.Mode(), err)
	}
}
