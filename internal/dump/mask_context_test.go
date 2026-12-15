package dump

import (
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

// B-199: under --mask-context a foreign key keeps its two sides equal only with
// a shared domain; a column without a domain gets values of its own.
func TestMaskContextForeignKeysNeedADomain(t *testing.T) {
	reg := mask.DefaultRegistry()
	base, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	salt, err := base.WithContext("staging-a")
	if err != nil {
		t.Fatal(err)
	}
	parse := func(parentDomain, childDomain string) *mask.Rules {
		rule := func(col, domain string) string {
			s := "  d." + col + ":\n    use: hash_keep_shape\n"
			if domain != "" {
				s += "    domain: " + domain + "\n"
			}
			return s
		}
		r, err := mask.Parse([]byte("version: 1\nrules:\n"+rule("parent.code", parentDomain)+rule("child.pcode", childDomain)), reg)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// No domain on either side: refused before any output, naming the key.
	_, err = parse("", "").Resolve(domainCatalog(), reg, &salt)
	if err == nil || !strings.Contains(err.Error(), `"fk"`) || !strings.Contains(err.Error(), "domain") {
		t.Fatalf("no domain: err = %v, want one that names the key fk and the domain", err)
	}
	// The same rules are fine without a context.
	if _, err := parse("", "").Resolve(domainCatalog(), reg, &base); err != nil {
		t.Fatalf("no context: %v", err)
	}

	// A shared domain: both sides give one value one output.
	plan, err := parse("code", "code").Resolve(domainCatalog(), reg, &salt)
	if err != nil {
		t.Fatal(err)
	}
	parentInfo, err := domainTableInfo("parent", "code", plan)
	if err != nil {
		t.Fatal(err)
	}
	childInfo, err := domainTableInfo("child", "pcode", plan)
	if err != nil {
		t.Fatal(err)
	}
	p := maskedValues(t, plan, parentInfo, "ALPHA-1234")
	c := maskedValues(t, plan, childInfo, "ALPHA-1234")
	if p[0] != c[0] || p[0] == "ALPHA-1234" {
		t.Errorf("parent %q, child %q", p[0], c[0])
	}
	// Another context gives another value for the same domain.
	other, _ := base.WithContext("staging-b")
	plan2, err := parse("code", "code").Resolve(domainCatalog(), reg, &other)
	if err != nil {
		t.Fatal(err)
	}
	parent2, _ := domainTableInfo("parent", "code", plan2)
	if q := maskedValues(t, plan2, parent2, "ALPHA-1234"); q[0] == p[0] {
		t.Errorf("two contexts gave %q", q[0])
	}
}
