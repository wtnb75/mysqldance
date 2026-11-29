package mask

import (
	"strings"
	"testing"
)

// coverageCatalog has a plain table (shop.users: id, email, note) and a table with
// JSON columns (shop.docs: id, doc, req, name).
func coverageCatalog() Catalog {
	cat := docsCatalog()
	cat.Databases["shop"][0].Columns = append(cat.Databases["shop"][0].Columns, col("extra", "JSON", "json", "json", "", true))
	cat.Databases["shop"] = append(cat.Databases["shop"], CatalogTable{Name: "users", Columns: []CatalogColumn{
		{Name: "id", TypeName: "INT", ColumnType: "int", DataType: "int"},
		{Name: "email", TypeName: "VARCHAR", ColumnType: "varchar(80)", DataType: "varchar", CharacterSet: "utf8mb4"},
		{Name: "note", TypeName: "TEXT", ColumnType: "text", DataType: "text", CharacterSet: "utf8mb4", Nullable: true},
		{Name: "tel", TypeName: "VARCHAR", ColumnType: "varchar(20)", DataType: "varchar", CharacterSet: "utf8mb4"},
	}})
	return cat
}

func coverageOf(t *testing.T, src string) *Coverage {
	t.Helper()
	reg := DefaultRegistry()
	r, err := Parse([]byte(src), reg)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cov, err := r.Coverage(coverageCatalog(), reg)
	if err != nil {
		t.Fatalf("Coverage: %v", err)
	}
	return cov
}

func TestCoverageOfAPlainColumn(t *testing.T) {
	cov := coverageOf(t, `
version: 1
rules:
  shop.users.email:
    use: fixed
    value: x
  shop.users.note:
    use: keep
  shop.users.tel:
    quasi: true
  shop.users.*:
    use: keep
`)
	for _, tt := range []struct {
		column string
		want   bool
	}{
		{"email", true},
		{"EMAIL", true}, // column names are compared without regard to case
		{"note", false}, // keep records a decision, but the finding stays
		{"tel", false},  // quasi only: a dump does nothing for it
		{"id", false},   // no rule of its own: the wildcard is keep, never a cover
		{"nope", false},
	} {
		if got := cov.Masked("shop", "users", tt.column, ""); got != tt.want {
			t.Errorf("Masked(users.%s) = %v, want %v", tt.column, got, tt.want)
		}
	}
	if cov.Masked("shop", "orders", "email", "") || cov.Masked("blog", "users", "email", "") {
		t.Error("a rule covered a column of another table")
	}
}

func TestCoverageOfAJSONColumn(t *testing.T) {
	cov := coverageOf(t, `
version: 1
rules:
  shop.docs.doc:
    paths:
      $.profile:
        use: nullify
      $.tags[0]:
        use: nullify
      $.keepme:
        use: keep
  shop.docs.extra:
    use: nullify
`)
	for _, tt := range []struct {
		path string
		want bool
	}{
		{"$.profile", true},       // the same path
		{"$.profile.email", true}, // below a path that has a transform
		{"$.profile.list[*]", true},
		{"$.tags[*]", false}, // a rule on [0] masks the first element only
		{"$.tags[0]", true},
		{"$.tags[1]", false},
		{"$.other", false},
		{"$.keepme", false}, // keep does not cover
		{"$.keepme.sub", false},
		{"$", false}, // an ancestor of a rule is not covered
		{"", false},  // a value that is not JSON: no path rule applies
		{"*", false}, // beyond the limit of paths: always unmasked
	} {
		if got := cov.Masked("shop", "docs", "doc", tt.path); got != tt.want {
			t.Errorf("Masked(docs.doc, %q) = %v, want %v", tt.path, got, tt.want)
		}
	}
	// A transform on the whole JSON column covers every finding of it, whatever the path.
	for _, p := range []string{"", "$.a", "*"} {
		if !cov.Masked("shop", "docs", "extra", p) {
			t.Errorf("Masked(docs.extra, %q) = false, want true", p)
		}
	}
}

func TestCoverageWildcardRuleCoversElements(t *testing.T) {
	cov := coverageOf(t, "version: 1\nrules:\n  shop.docs.doc:\n    paths:\n      $.tags[*]:\n        use: nullify\n")
	for path, want := range map[string]bool{"$.tags[*]": true, "$.tags[*].a": true, "$.tags": false, "$.other[*]": false} {
		if got := cov.Masked("shop", "docs", "doc", path); got != want {
			t.Errorf("Masked(%q) = %v, want %v", path, got, want)
		}
	}
}

// A path rule is applied to the value at its path. Below it there is a container
// (an object or an array), which only nullify can replace; fixed and the hashes
// refuse it, so the dump fails instead of masking what is inside.
func TestCoverageBelowAPathNeedsAContainerTransform(t *testing.T) {
	cov := coverageOf(t, `
version: 1
rules:
  shop.docs.doc:
    paths:
      $.gone:
        use: nullify
      $.fix:
        use: fixed
        value: x
`)
	for path, want := range map[string]bool{
		"$.gone": true, "$.gone.a": true, "$.gone.list[*]": true,
		"$.fix": true, "$.fix.a": false, "$.fix[*]": false,
	} {
		if got := cov.Masked("shop", "docs", "doc", path); got != want {
			t.Errorf("Masked(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestCoverageChecksARuleThatNeedsASalt(t *testing.T) {
	cov := coverageOf(t, "version: 1\nrules:\n  shop.users.email:\n    use: hash_keep_shape\n")
	if !cov.Masked("shop", "users", "email", "") {
		t.Error("a salted transform was not counted")
	}
}

func TestCoverageFollowsTheCatalogSpelling(t *testing.T) {
	cat := coverageCatalog()
	cat.FoldTableCase = true
	reg := DefaultRegistry()
	r, err := Parse([]byte("version: 1\nrules:\n  SHOP.Users.EMAIL:\n    use: fixed\n    value: x\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	cov, err := r.Coverage(cat, reg)
	if err != nil {
		t.Fatal(err)
	}
	if !cov.Masked("shop", "users", "email", "") || !cov.Masked("Shop", "USERS", "Email", "") {
		t.Error("the spelling of the rule or of the finding decided the cover")
	}
}

func TestCoverageNeedsNoQuasiAndChecksTheRules(t *testing.T) {
	reg := DefaultRegistry()
	r, err := Parse([]byte("version: 1\nrules:\n  shop.users.email:\n    use: fixed\n    value: x\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Coverage(coverageCatalog(), reg); err != nil {
		t.Errorf("Coverage without a quasi mark: %v", err)
	}
	bad, err := Parse([]byte("version: 1\nrules:\n  shop.users.nope:\n    use: fixed\n    value: x\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.Coverage(coverageCatalog(), reg); err == nil || !strings.Contains(err.Error(), "no such column") {
		t.Errorf("error = %v, want the error of the rule", err)
	}
}
