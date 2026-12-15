package mask

import (
	"bytes"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

func fileRule(t *testing.T, body string) Rule {
	t.Helper()
	r, err := Parse([]byte("version: 1\nrules:\n  shop.users.v:\n"+body), DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return r.Entries[0].Rule
}

func TestParseTagMatchesRulesFile(t *testing.T) {
	cases := []struct{ comment, yaml string }{
		{"@mask:hash_email", "    use: hash_email\n"},
		{"the mail @mask:hash_email(host=example.com) of the user", "    use: hash_email\n    host: example.com\n"},
		{"@mask:hash_email( host = example.com )", "    use: hash_email\n    host: example.com\n"},
		{"@mask:hash_keep_shape(domain=users)", "    use: hash_keep_shape\n    domain: users\n"},
		{"x @mask:keep.", "    use: keep\n"},
	}
	for _, c := range cases {
		got, _, found, err := ParseTag(c.comment, DefaultRegistry())
		if err != nil || !found {
			t.Fatalf("%q: found=%v err=%v", c.comment, found, err)
		}
		if want := fileRule(t, c.yaml); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: rule = %+v, want %+v", c.comment, got, want)
		}
	}
}

func TestParseTagNoTag(t *testing.T) {
	_, _, found, err := ParseTag("just a comment, mask: nothing", DefaultRegistry())
	if found || err != nil {
		t.Errorf("found=%v err=%v", found, err)
	}
}

func TestParseTagErrorsHoldNoContent(t *testing.T) {
	cases := []string{
		"@mask:no_such_transform_SECRET",
		"@mask:hash_email(bogus_SECRET=1)",
		"@mask:hash_email(host=)",
		"@mask:hash_email(host=a.com",
		"@mask:hash_email(SECRET)",
		"@mask:hash_email(host=a, host=b)",
		"@mask:hash_email(when=SECRET)",
		"@mask:hash_email @mask:keep SECRET",
		"@mask:(SECRET)",
		"@mask:scan_replace(config=/etc/SECRET)",
	}
	for _, c := range cases {
		_, _, found, err := ParseTag(c, DefaultRegistry())
		if !found || err == nil {
			t.Errorf("%q: found=%v err=%v, want an error", c, found, err)
			continue
		}
		for _, leak := range []string{"SECRET", "no_such_transform", "a.com", "hash_email"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%q: error %q holds %q", c, err, leak)
			}
		}
	}
}

func tagCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {
		{Name: "users", Columns: []CatalogColumn{
			{Name: "id", TypeName: "INT"},
			{Name: "email", TypeName: "VARCHAR", ColumnType: "varchar(100)", DataType: "varchar", CharacterSet: "utf8mb4"},
			{Name: "note", TypeName: "TEXT"},
		}},
		{Name: "v_users", View: true, Columns: []CatalogColumn{{Name: "email", TypeName: "VARCHAR"}}},
	}}}
}

func TestWithTagsOnly(t *testing.T) {
	tags := []ColumnTag{
		{DB: "shop", Table: "users", Column: "email", Comment: "@mask:hash_email(host=example.com)"},
		{DB: "shop", Table: "users", Column: "note", Comment: "@mask:keep"},
		{DB: "shop", Table: "v_users", Column: "email", Comment: "@mask:no_such"}, // a view: skipped
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	r, err := WithTags(nil, tags, tagCatalog(), DefaultRegistry(), log)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 2 || r.Entries[0].Spec != "shop.users.email" || r.Hash == "" {
		t.Fatalf("entries = %+v hash = %q", r.Entries, r.Hash)
	}
	salt := shapeSaltOf(t, "tag-salt-0123456789")
	if _, err := r.Resolve(tagCatalog(), DefaultRegistry(), salt); err != nil {
		t.Fatal(err)
	}
	// keep decides the column for --strict-columns.
	err = r.CheckStrictColumns(tagCatalog())
	if err == nil || strings.Contains(err.Error(), "note") || !strings.Contains(err.Error(), "shop.users.id") {
		t.Errorf("CheckStrictColumns = %v", err)
	}
	// A transform that needs a salt gives the usual error without one.
	if _, err := r.Resolve(tagCatalog(), DefaultRegistry(), nil); err == nil || !strings.Contains(err.Error(), "needs a salt") || !strings.Contains(err.Error(), "@mask tag of column shop.users.email") {
		t.Errorf("Resolve without salt = %v", err)
	}
}

func TestWithTagsKeepIsNotCountedByStrictRules(t *testing.T) {
	tags := []ColumnTag{
		{DB: "shop", Table: "users", Column: "email", Comment: "@mask:hash_email(host=example.com)"},
		{DB: "shop", Table: "users", Column: "note", Comment: "@mask:keep"},
	}
	r, err := WithTags(nil, tags, tagCatalog(), DefaultRegistry(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := r.Resolve(tagCatalog(), DefaultRegistry(), shapeSaltOf(t, "tag-salt-0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	cols := []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "email", TypeName: "VARCHAR"},
		{Name: "note", TypeName: "TEXT"},
	}
	fn, err := plan.Table("shop", "users", cols)
	if err != nil {
		t.Fatal(err)
	}
	// The email is NULL in every row: the tag did nothing. The kept note is no miss.
	row := []sqlvalue.Value{
		sqlvalue.NewValue("INT", []byte("1"), false),
		sqlvalue.NewValue("VARCHAR", nil, true),
		sqlvalue.NewValue("TEXT", []byte("n"), false),
	}
	if err := fn(row); err != nil {
		t.Fatal(err)
	}
	got := plan.Usage()
	if len(got) != 1 || got[0].Column != "email" || !got[0].Unused() {
		t.Errorf("usage = %+v, want only the unused email tag", got)
	}
}

func TestWithTagsHashDoesNotDependOnTagOrder(t *testing.T) {
	a := ColumnTag{DB: "shop", Table: "users", Column: "email", Comment: "@mask:hash_email"}
	b := ColumnTag{DB: "shop", Table: "users", Column: "note", Comment: "@mask:keep"}
	log := slog.New(slog.DiscardHandler)
	r1, err := WithTags(nil, []ColumnTag{a, b}, tagCatalog(), DefaultRegistry(), log)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := WithTags(nil, []ColumnTag{b, a}, tagCatalog(), DefaultRegistry(), log)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Hash != r2.Hash {
		t.Errorf("hash differs with the order of the tags: %q, %q", r1.Hash, r2.Hash)
	}
}

func TestWithTagsBadTagOnAColumnOfTheFileStopsTheRun(t *testing.T) {
	reg := DefaultRegistry()
	file, err := Parse([]byte("version: 1\nrules:\n  shop.users.email:\n    use: keep\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	tags := []ColumnTag{{DB: "shop", Table: "users", Column: "email", Comment: "@mask:nope"}}
	if _, err := WithTags(file, tags, tagCatalog(), reg, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("want an error for a tag that cannot be read, also where the file wins")
	}
}

func TestWithTagsFileWins(t *testing.T) {
	reg := DefaultRegistry()
	file, err := Parse([]byte("version: 1\nrules:\n  shop.users.email:\n    use: keep\n  shop.users.note:\n    quasi: true\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	tags := []ColumnTag{
		{DB: "shop", Table: "users", Column: "email", Comment: "@mask:hash_email"},
		{DB: "shop", Table: "users", Column: "note", Comment: "@mask:keep"},
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	r, err := WithTags(file, tags, tagCatalog(), reg, log)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 2 || r.Entries[0].Rule.Use != "keep" || r.Entries[0].Tag {
		t.Fatalf("entries = %+v", r.Entries)
	}
	if !strings.Contains(buf.String(), "mask tag ignored") || !strings.Contains(buf.String(), "shop.users.email") {
		t.Errorf("log = %q", buf.String())
	}
	// The quasi-only rule takes the transform of the tag and stays quasi.
	if e := r.Entries[1]; e.Rule.Use != "keep" || !e.Rule.Quasi {
		t.Errorf("quasi entry = %+v", e.Rule)
	}
	if len(file.Entries) != 2 || file.Entries[1].Rule.Use != "" {
		t.Error("the rules passed in were changed")
	}
}

func TestWithTagsErrorsNameColumnOnly(t *testing.T) {
	tags := []ColumnTag{
		{DB: "shop", Table: "users", Column: "email", Comment: "pw=SECRET @mask:nope"},
		{DB: "shop", Table: "users", Column: "note", Comment: "@mask:keep @mask:keep SECRET"},
	}
	_, err := WithTags(nil, tags, tagCatalog(), DefaultRegistry(), slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	if strings.Contains(msg, "SECRET") || strings.Contains(msg, "nope") || !strings.Contains(msg, "shop.users.email") || !strings.Contains(msg, "shop.users.note") {
		t.Errorf("error = %q", msg)
	}
}

func TestSplitTagArgsKeepsBracketsAndQuotes(t *testing.T) {
	end, parts, ok := splitTagArgs(`from=a, via=[lower, trim], v="x,)y") tail`)
	if !ok || end != strings.Index(`from=a, via=[lower, trim], v="x,)y") tail`, `") tail`)+1 || len(parts) != 3 || parts[1] != ` via=[lower, trim]` {
		t.Errorf("end=%d parts=%q ok=%v", end, parts, ok)
	}
}
