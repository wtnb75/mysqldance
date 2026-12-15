package dump

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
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

// B-199 against a real server: under --mask-context the two sides of a foreign
// key match with a shared domain, a key without one is refused (the catalog of
// the server gives the key), and a column with no domain gets values of its own.
func TestMaskContextForeignKeysAgainstAServer(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (id INT PRIMARY KEY, code VARCHAR(40) NOT NULL, UNIQUE KEY uq_code (code))",
		"CREATE TABLE child (id INT PRIMARY KEY, pcode VARCHAR(40) NULL, KEY ix_pcode (pcode), CONSTRAINT fk_pcode FOREIGN KEY (pcode) REFERENCES parent (code))",
		"CREATE TABLE other (id INT PRIMARY KEY, code VARCHAR(40) NOT NULL)",
		"INSERT INTO parent VALUES (1,'alpha-RAW-0001'),(2,'bravo-RAW-0002'),(3,'charlie-RAW-0003')",
		"INSERT INTO child VALUES (1,'alpha-RAW-0001'),(2,'alpha-RAW-0001'),(3,'charlie-RAW-0003'),(4,NULL)",
		"INSERT INTO other VALUES (1,'alpha-RAW-0001'),(2,'bravo-RAW-0002'),(3,'charlie-RAW-0003')",
	)
	base, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	salt, err := base.WithContext("staging-a")
	if err != nil {
		t.Fatal(err)
	}
	parse := func(domain string) *mask.Rules {
		t.Helper()
		src := fmt.Sprintf("version: 1\nrules:\n  %[1]s.parent.code:\n    use: hash_keep_shape\n%[2]s  %[1]s.child.pcode:\n    use: hash_keep_shape\n%[2]s  %[1]s.other.code:\n    use: hash_keep_shape\n", db, domain)
		rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	run := func(dir string, rules *mask.Rules, s *mask.Salt) error {
		return Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: s, MaskContext: "staging-a"})
	}

	missing := filepath.Join(t.TempDir(), "new", "out")
	err = run(missing, parse(""), &salt)
	if err == nil || !strings.Contains(err.Error(), `foreign key "fk_pcode"`) || !strings.Contains(err.Error(), "domain") {
		t.Fatalf("neither side with a domain: err = %v", err)
	}
	if exists(t, filepath.Dir(missing)) {
		t.Error("a refused run created the output directory")
	}

	// The same rules pass with no context.
	if err := run(t.TempDir(), parse(""), &base); err != nil {
		t.Fatalf("no context: %v", err)
	}

	dir := t.TempDir()
	if err := run(dir, parse("    domain: code\n"), &salt); err != nil {
		t.Fatalf("Run: %v", err)
	}
	files := readFiles(t, dir)
	out := t.TempDir()
	for name, text := range files {
		if strings.Contains(text, "RAW") {
			t.Errorf("%s holds a raw value", name)
		}
		if err := os.WriteFile(filepath.Join(out, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, out)
	if got := queryRows(t, e, "SELECT COUNT(*) FROM child c JOIN parent p ON c.pcode = p.code"); !reflect.DeepEqual(got, []string{"3"}) {
		t.Errorf("children that find their parent = %v, want 3", got)
	}
	// No domain, no FK: the column has its own key, so no value matches.
	if got := queryRows(t, e, "SELECT COUNT(*) FROM other o JOIN parent p ON o.code = p.code"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("values of the column without a domain that equal the parent's = %v, want 0", got)
	}
}
