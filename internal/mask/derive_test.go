package mask

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// deriveCatalog has a table whose columns are made from `email`, tables whose
// keys hold a derived column, and columns of foreign keys, which a derived column
// must not be.
func deriveCatalog() Catalog {
	gen := col("gen", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true)
	gen.Generated = true
	return Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "accts",
		Columns: []CatalogColumn{
			col("id", "INT", "int", "int", "", false),
			col("email", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
			col("lower", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
			col("sha", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", true),
			col("sha_short", "VARCHAR", "varchar(32)", "varchar", "utf8mb4", true),
			col("small", "VARCHAR", "varchar(10)", "varchar", "utf8mb4", true),
			col("elat", "VARCHAR", "varchar(100)", "varchar", "latin1", true),
			col("dlat", "VARCHAR", "varchar(100)", "varchar", "latin1", true),
			col("n", "INT", "int", "int", "", true),
			gen,
			col("note", "TEXT", "text", "text", "utf8mb4", true),
			col("plain", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
			col("tiny", "TEXT", "tinytext", "tinytext", "utf8mb4", true),
			col("fkc", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
			col("fkd", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
			col("ch", "CHAR", "char(1)", "char", "utf8mb4", true),
			col("m3", "VARCHAR", "varchar(100)", "varchar", "utf8mb3", true),
		},
		OrderBy: []string{"id"},
		Indexes: []CatalogIndex{
			{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
			{Name: "uq_lower", Unique: true, Columns: []string{"lower"}},
		},
		ForeignKeys: []CatalogFK{{Name: "fk_c", Columns: []string{"fkc"}, RefDB: "shop", RefTable: "groups", RefColumns: []string{"name"}},
			{Name: "fk_d", Columns: []string{"fkd"}, RefDB: "shop", RefTable: "groups", RefColumns: []string{"alias"}}},
	}, {
		Name: "groups",
		Columns: []CatalogColumn{
			col("name", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", false),
			col("email", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
			col("alias", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", true),
		},
		OrderBy: []string{"name"},
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"name"}}},
	}, {
		Name: "keys",
		Columns: []CatalogColumn{
			col("code", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false),
			col("src", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false),
		},
		OrderBy: []string{"code"},
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"code"}}},
	},
		// The derived column comes first in the key, so it decides the order.
		derivePairTable("pairs", col("code", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false),
			col("src", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false)),
		derivePairTable("dated", col("code", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false),
			col("src", "DATE", "date", "date", "", false)),
		derivePairTable("latin", col("code", "VARCHAR", "varchar(64)", "varchar", "latin1", false),
			col("src", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false)),
		{
			// No primary key: the NOT NULL unique key orders the rows.
			Name: "uqkey",
			Columns: []CatalogColumn{
				col("code", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false),
				col("src", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", false),
			},
			OrderBy: []string{"code"},
			Indexes: []CatalogIndex{{Name: "uq_code", Unique: true, Columns: []string{"code"}}},
		}, {
			Name: "pkfk",
			Columns: []CatalogColumn{
				col("code", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", false),
				col("src", "VARCHAR", "varchar(100)", "varchar", "utf8mb4", false),
			},
			OrderBy:     []string{"code"},
			Indexes:     []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"code"}}},
			ForeignKeys: []CatalogFK{{Name: "fk_pk", Columns: []string{"code"}, RefDB: "shop", RefTable: "groups", RefColumns: []string{"name"}}},
		}}}}
}

// derivePairTable is a table whose primary key is its two columns, in this order.
func derivePairTable(name string, first, second CatalogColumn) CatalogTable {
	key := []string{first.Name, second.Name}
	return CatalogTable{
		Name:    name,
		Columns: []CatalogColumn{first, second},
		OrderBy: key,
		Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: key}},
	}
}

// deriveRules builds a rule file for shop.accts from lines of "column: yaml".
func deriveRules(lines ...string) string {
	var b strings.Builder
	b.WriteString("version: 1\nrules:\n")
	for _, l := range lines {
		b.WriteString(l)
		b.WriteString("\n")
	}
	return b.String()
}

const (
	emailFixed = "  shop.accts.email:\n    use: fixed\n    value: \"Ab@Example.COM\""
	lowerRule  = "  shop.accts.lower:\n    use: derive\n    from: email\n    via: [lower]"
)

func deriveColumns(cat Catalog, table string) []sqlvalue.Column {
	var cols []sqlvalue.Column
	for _, tbl := range cat.Databases["shop"] {
		if tbl.Name != table {
			continue
		}
		for _, c := range tbl.Columns {
			if !c.Generated {
				cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
			}
		}
	}
	return cols
}

// deriveRow builds a row of shop.accts: a column that is not in values is "0" (id
// and n) or "x", and a nil value is NULL.
func deriveRow(cols []sqlvalue.Column, values map[string]*string) []sqlvalue.Value {
	row := make([]sqlvalue.Value, len(cols))
	for i, c := range cols {
		v, ok := values[c.Name]
		switch {
		case ok && v == nil:
			row[i] = sqlvalue.NewValue(c.TypeName, nil, true)
		case ok:
			row[i] = sqlvalue.NewValue(c.TypeName, []byte(*v), false)
		default:
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("x"), false)
		}
	}
	return row
}

//go:fix inline
func deriveRunner(t *testing.T, rules string) (*Plan, func(values map[string]*string) (map[string]string, error)) {
	t.Helper()
	plan, err := resolveRules(t, deriveCatalog(), rules, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	cols := deriveColumns(deriveCatalog(), "accts")
	fn, err := plan.Table("shop", "accts", cols)
	if err != nil {
		t.Fatal(err)
	}
	return plan, func(values map[string]*string) (map[string]string, error) {
		row := deriveRow(cols, values)
		if err := fn(row); err != nil {
			return nil, err
		}
		out := map[string]string{}
		for i, c := range cols {
			if row[i].IsNull() {
				out[c.Name] = "<NULL>"
			} else {
				out[c.Name] = string(row[i].Bytes())
			}
		}
		return out, nil
	}
}

func TestDeriveIsRegistered(t *testing.T) {
	tr, ok := DefaultRegistry().Lookup("derive")
	if !ok {
		t.Fatal("derive is not registered")
	}
	if tr.NeedsSalt || !tr.BreaksKeys || !tr.UniqueChecked || !tr.NoDomain || !tr.Derived {
		t.Errorf("transform = %+v", tr)
	}
	if len(tr.Args) != 2 || tr.Args[0].Name != "from" || tr.Args[0].Kind != ArgString || !tr.Args[0].Required ||
		tr.Args[1].Name != "via" || tr.Args[1].Kind != ArgStringList || !tr.Args[1].Required {
		t.Errorf("args = %+v", tr.Args)
	}
	if tr.BuildLeaf != nil {
		t.Error("derive must not be usable under a JSON path")
	}
}

func TestDeriveViaMustBeAListOfStrings(t *testing.T) {
	for _, via := range []string{"lower", "5", "[1, 2]", "[lower, [upper]]", "{a: b}"} {
		src := deriveRules("  shop.accts.lower:\n    use: derive\n    from: email\n    via: " + via)
		if _, err := Parse([]byte(src), DefaultRegistry()); err == nil || !strings.Contains(err.Error(), "via") {
			t.Errorf("via %s: err = %v", via, err)
		}
	}
	r, err := Parse([]byte(deriveRules(lowerRule)), DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Entries[0].Rule.Args["via"]; len(got.([]string)) != 1 || got.([]string)[0] != "lower" {
		t.Errorf("via = %#v", got)
	}
}

// The derived column follows the transformed column, wherever the rule is in the
// file.
func TestDeriveFollowsTheTransformedColumn(t *testing.T) {
	for name, rules := range map[string]string{
		"from first":  deriveRules(emailFixed, lowerRule),
		"from second": deriveRules(lowerRule, emailFixed),
	} {
		_, run := deriveRunner(t, rules)
		got, err := run(map[string]*string{"email": new("Original@Host.com"), "lower": new("old")})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got["email"] != "Ab@Example.COM" || got["lower"] != "ab@example.com" {
			t.Errorf("%s: email = %q, lower = %q", name, got["email"], got["lower"])
		}
	}
}

func TestDeriveFollowsAHashedColumn(t *testing.T) {
	rules := deriveRules("  shop.accts.email:\n    use: hash_keep_shape", lowerRule)
	_, run := deriveRunner(t, rules)
	got, err := run(map[string]*string{"email": new("Alice@Example.com")})
	if err != nil {
		t.Fatal(err)
	}
	if got["email"] == "Alice@Example.com" || got["lower"] != strings.ToLower(got["email"]) {
		t.Errorf("email = %q, lower = %q", got["email"], got["lower"])
	}
}

func TestDeriveFromKeep(t *testing.T) {
	rules := deriveRules("  shop.accts.email:\n    use: keep", lowerRule)
	_, run := deriveRunner(t, rules)
	got, err := run(map[string]*string{"email": new("Bob@X.com")})
	if err != nil {
		t.Fatal(err)
	}
	if got["email"] != "Bob@X.com" || got["lower"] != "bob@x.com" {
		t.Errorf("got %v", got)
	}
}

func TestDeriveFunctions(t *testing.T) {
	in := "  Ab@Example.COM \u00c9\u00df "
	tests := []struct {
		via  string
		want string
	}{
		{"[lower]", "  ab@example.com \u00e9\u00df "},
		{"[upper]", "  AB@EXAMPLE.COM \u00c9\u00df "}, // ß has no single-character upper case
		{"[trim]", "Ab@Example.COM \u00c9\u00df"},
		{"[sha256]", hex.EncodeToString(func() []byte { s := sha256.Sum256([]byte(in)); return s[:] }())},
		{"[md5]", hex.EncodeToString(func() []byte { s := md5.Sum([]byte(in)); return s[:] }())},
		{"[sha1]", hex.EncodeToString(func() []byte { s := sha1.Sum([]byte(in)); return s[:] }())},
		{"[trim, lower, sha256]", hex.EncodeToString(func() []byte { s := sha256.Sum256([]byte("ab@example.com \u00e9\u00df")); return s[:] }())},
	}
	for _, tt := range tests {
		rules := deriveRules("  shop.accts.email:\n    use: keep", "  shop.accts.plain:\n    use: derive\n    from: email\n    via: "+tt.via)
		_, run := deriveRunner(t, rules)
		got, err := run(map[string]*string{"email": new(in)})
		if err != nil {
			t.Errorf("via %s: %v", tt.via, err)
			continue
		}
		if got["plain"] != tt.want {
			t.Errorf("via %s: got %q, want %q", tt.via, got["plain"], tt.want)
		}
	}
}

func TestDeriveKnownDigestsOfTheEmptyString(t *testing.T) {
	for via, want := range map[string]string{
		"sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"md5":    "d41d8cd98f00b204e9800998ecf8427e",
		"sha1":   "da39a3ee5e6b4b0d3255bfef95601890afd80709",
	} {
		rules := deriveRules("  shop.accts.email:\n    use: keep", "  shop.accts.sha:\n    use: derive\n    from: email\n    via: ["+via+"]")
		_, run := deriveRunner(t, rules)
		got, err := run(map[string]*string{"email": new("")})
		if err != nil {
			t.Fatalf("%s: %v", via, err)
		}
		if got["sha"] != want {
			t.Errorf("%s of \"\" = %q, want %q", via, got["sha"], want)
		}
	}
}

func TestDeriveNullStaysNull(t *testing.T) {
	_, run := deriveRunner(t, deriveRules(emailFixed, lowerRule))
	got, err := run(map[string]*string{"email": nil, "lower": new("old")})
	if err != nil {
		t.Fatal(err)
	}
	// fixed leaves a NULL as it is, and so does derive, whatever the column held.
	if got["email"] != "<NULL>" || got["lower"] != "<NULL>" {
		t.Errorf("got %v", got)
	}
	// A value in the derived column that was NULL is still derived.
	_, run = deriveRunner(t, deriveRules(emailFixed, lowerRule))
	got, err = run(map[string]*string{"email": new("A@b"), "lower": nil})
	if err != nil {
		t.Fatal(err)
	}
	if got["lower"] != "ab@example.com" {
		t.Errorf("lower = %q", got["lower"])
	}
}

func TestDeriveRefusals(t *testing.T) {
	derive := func(column, from, via string) string {
		return "  shop.accts." + column + ":\n    use: derive\n    from: " + from + "\n    via: " + via
	}
	emailKeep := "  shop.accts.email:\n    use: keep"
	tests := []struct {
		name  string
		rules string
		want  string
	}{
		{"from has no rule", deriveRules(derive("lower", "email", "[lower]")), "no rule"},
		{"from has only quasi", deriveRules("  shop.accts.email:\n    quasi: true", derive("lower", "email", "[lower]")), "no rule"},
		{"from is itself", deriveRules(derive("lower", "lower", "[lower]")), "itself"},
		{"from is itself in another case", deriveRules(derive("lower", "LOWER", "[lower]")), "itself"},
		{"from is a derived column", deriveRules(emailKeep, derive("sha", "email", "[sha256]"), derive("lower", "sha", "[lower]")), "derive"},
		{"from does not exist", deriveRules(derive("lower", "nope", "[lower]")), "no such column"},
		{"from is generated", deriveRules("  shop.accts.gen:\n    use: keep", derive("lower", "gen", "[lower]")), "generated"},
		{"from is of another type", deriveRules("  shop.accts.n:\n    use: keep", derive("lower", "n", "[lower]")), "type"},
		{"derived column is of another type", deriveRules(emailKeep, derive("n", "email", "[lower]")), "does not apply"},
		{"unknown function", deriveRules(emailKeep, derive("lower", "email", "[reverse]")), "reverse"},
		{"empty via", deriveRules(emailKeep, derive("lower", "email", "[]")), "via"},
		{"sha256 in varchar(32)", deriveRules(emailKeep, derive("sha_short", "email", "[sha256]")), "64"},
		{"sha256 then lower in varchar(32)", deriveRules(emailKeep, derive("sha_short", "email", "[sha256, lower]")), "64"},
		{"sha256 in tinytext is fine but md5 chain longer than varchar(10)", deriveRules(emailKeep, derive("small", "email", "[md5]")), "32"},
		{"domain", deriveRules(emailKeep, derive("lower", "email", "[lower]")+"\n    domain: d"), "domain"},
		{"when", deriveRules(emailKeep, derive("lower", "email", "[lower]")+"\n    when: id > 1"), "when"},
		{"key with a column the dump cannot sort", deriveRules("  shop.dated.src:\n    use: keep", "  shop.dated.code:\n    use: derive\n    from: src\n    via: [lower]"), "type"},
		{"key of a character set with another order", deriveRules("  shop.latin.src:\n    use: keep", "  shop.latin.code:\n    use: derive\n    from: src\n    via: [lower]"), "character set"},
		{"primary key that is a foreign key child", deriveRules("  shop.pkfk.src:\n    use: keep", "  shop.pkfk.code:\n    use: derive\n    from: src\n    via: [lower]"), `part of the foreign key "fk_pk"`},
		{"referenced column", deriveRules("  shop.groups.email:\n    use: keep", "  shop.groups.alias:\n    use: derive\n    from: email\n    via: [lower]"), `referenced by the foreign key "fk_d"`},
		{"referenced primary key", deriveRules("  shop.groups.email:\n    use: keep", "  shop.groups.name:\n    use: derive\n    from: email\n    via: [lower]"), "referenced by the foreign key"},
		{"foreign key child", deriveRules(emailKeep, derive("fkc", "email", "[lower]")), "foreign key"},
		{"foreign key child with a derived parent of the same rule", deriveRules(emailKeep, derive("fkd", "email", "[lower]"),
			"  shop.groups.email:\n    use: keep", "  shop.groups.alias:\n    use: derive\n    from: email\n    via: [lower]"), "foreign key"},
		{"char(1) cannot hold a hash", deriveRules(emailKeep, derive("ch", "email", "[sha256]")), "64"},
	}
	for _, tt := range tests {
		_, err := resolveRules(t, deriveCatalog(), tt.rules, shapeSaltOf(t, shapeSalt))
		if err == nil {
			t.Errorf("%s: no error", tt.name)
			continue
		}
		if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tt.want)) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
}

func TestDeriveFitsTheColumn(t *testing.T) {
	emailKeep := "  shop.accts.email:\n    use: keep"
	for _, rules := range []string{
		deriveRules(emailKeep, "  shop.accts.sha:\n    use: derive\n    from: email\n    via: [sha256]"),
		deriveRules(emailKeep, "  shop.accts.sha:\n    use: derive\n    from: email\n    via: [sha256, upper]"),
		deriveRules(emailKeep, "  shop.accts.sha_short:\n    use: derive\n    from: email\n    via: [md5]"),
		deriveRules(emailKeep, "  shop.accts.note:\n    use: derive\n    from: email\n    via: [sha256]"),
		deriveRules(emailKeep, "  shop.accts.tiny:\n    use: derive\n    from: email\n    via: [sha256]"),
		deriveRules(emailKeep, "  shop.accts.small:\n    use: derive\n    from: email\n    via: [lower]"), // known only per row
	} {
		if _, err := resolveRules(t, deriveCatalog(), rules, shapeSaltOf(t, shapeSalt)); err != nil {
			t.Errorf("%s: %v", rules, err)
		}
	}
}

func TestDeriveValueThatDoesNotFitIsAnErrorWithoutTheValue(t *testing.T) {
	rules := deriveRules("  shop.accts.email:\n    use: keep", "  shop.accts.small:\n    use: derive\n    from: email\n    via: [lower]")
	_, run := deriveRunner(t, rules)
	secret := "SECRET-VALUE-LONGER-THAN-TEN"
	if _, err := run(map[string]*string{"email": new("short")}); err != nil {
		t.Fatal(err)
	}
	_, err := run(map[string]*string{"email": new(secret)})
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(strings.ToLower(err.Error()), "secret") || !strings.Contains(err.Error(), "small") {
		t.Errorf("err = %v", err)
	}
}

// A character outside the basic multilingual plane (an emoji) is kept by lower, but
// a utf8mb3 column cannot hold it: an error, not a value the restore truncates.
func TestDeriveDestinationCharacterSet(t *testing.T) {
	rules := deriveRules("  shop.accts.email:\n    use: keep", "  shop.accts.m3:\n    use: derive\n    from: email\n    via: [lower]")
	_, run := deriveRunner(t, rules)
	got, err := run(map[string]*string{"email": new("AÉ@x")})
	if err != nil || got["m3"] != "aé@x" {
		t.Errorf("BMP character: got %q, err %v", got["m3"], err)
	}
	if _, err := run(map[string]*string{"email": new("a\U0001F600@x")}); err == nil || !strings.Contains(err.Error(), "m3") {
		t.Errorf("four-byte character: err = %v", err)
	}
}

func TestDeriveCharacterHandling(t *testing.T) {
	// Non-ASCII text in a character set that is not known to hold it, and bytes that
	// are not UTF-8, are errors for lower and upper, never a guess.
	rules := deriveRules("  shop.accts.elat:\n    use: keep", "  shop.accts.dlat:\n    use: derive\n    from: elat\n    via: [lower]")
	_, run := deriveRunner(t, rules)
	if _, err := run(map[string]*string{"elat": new("ABC")}); err != nil {
		t.Fatal(err)
	}
	if _, err := run(map[string]*string{"elat": new("\u00c9")}); err == nil {
		t.Error("latin1 column with a non-ASCII value: no error")
	}
	rules = deriveRules("  shop.accts.email:\n    use: keep", lowerRule)
	_, run = deriveRunner(t, rules)
	if _, err := run(map[string]*string{"email": new("\xff\xfe")}); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("invalid UTF-8: err = %v", err)
	}
	// A hash takes any bytes.
	rules = deriveRules("  shop.accts.email:\n    use: keep", "  shop.accts.sha:\n    use: derive\n    from: email\n    via: [sha256]")
	_, run = deriveRunner(t, rules)
	if _, err := run(map[string]*string{"email": new("\xff\xfe")}); err != nil {
		t.Errorf("sha256 of bytes: %v", err)
	}
}

func TestDeriveUniqueColumnIsChecked(t *testing.T) {
	plan, err := resolveRules(t, deriveCatalog(), deriveRules(emailFixed, lowerRule), shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	checks, err := plan.Uniques("shop", "accts", deriveColumns(deriveCatalog(), "accts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || checks[0].Index != "uq_lower" {
		t.Errorf("checks = %+v", checks)
	}
}

func TestDeriveUsageCountsRowsWhereTheSourceIsNotNull(t *testing.T) {
	plan, run := deriveRunner(t, deriveRules(emailFixed, lowerRule))
	for _, v := range []*string{new("a"), nil, new("b")} {
		if _, err := run(map[string]*string{"email": v}); err != nil {
			t.Fatal(err)
		}
	}
	var got *RuleUsage
	for _, u := range plan.Usage() {
		if u.Column == "lower" {
			got = &u
		}
	}
	if got == nil || got.Use != "derive" || got.Hits != 2 || got.Rows != 3 {
		t.Errorf("usage = %+v", got)
	}
}

func TestDeriveIsSafeForConcurrentUse(t *testing.T) {
	rules := deriveRules("  shop.accts.email:\n    use: keep", "  shop.accts.sha:\n    use: derive\n    from: email\n    via: [lower, sha256]")
	plan, err := resolveRules(t, deriveCatalog(), rules, shapeSaltOf(t, shapeSalt))
	if err != nil {
		t.Fatal(err)
	}
	cols := deriveColumns(deriveCatalog(), "accts")
	fn, err := plan.Table("shop", "accts", cols)
	if err != nil {
		t.Fatal(err)
	}
	want := func() string { s := sha256.Sum256([]byte("a@b")); return hex.EncodeToString(s[:]) }()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				row := deriveRow(cols, map[string]*string{"email": new("A@B")})
				if err := fn(row); err != nil {
					t.Error(err)
					return
				}
				for i, c := range cols {
					if c.Name == "sha" && string(row[i].Bytes()) != want {
						t.Errorf("sha = %q", row[i].Bytes())
					}
				}
			}
		})
	}
	wg.Wait()
}

// A derived column is covered when the column it reads is: a lower-cased or hashed
// copy of an unmasked column is not (an unsalted hash can be found again).
func TestDeriveCoverage(t *testing.T) {
	cover := func(rules string) *Coverage {
		reg := DefaultRegistry()
		r, err := Parse([]byte(rules), reg)
		if err != nil {
			t.Fatal(err)
		}
		cov, err := r.Coverage(deriveCatalog(), reg)
		if err != nil {
			t.Fatal(err)
		}
		return cov
	}
	keep := "  shop.accts.email:\n    use: keep"
	if cover(deriveRules(keep, lowerRule)).Masked("shop", "accts", "lower", "") {
		t.Error("lower of an unmasked column counts as masked")
	}
	if !cover(deriveRules(emailFixed, lowerRule)).Masked("shop", "accts", "lower", "") {
		t.Error("lower of a masked column does not count as masked")
	}
	if cover(deriveRules(keep, "  shop.accts.sha:\n    use: derive\n    from: email\n    via: [lower, sha256]")).Masked("shop", "accts", "sha", "") {
		t.Error("an unsalted hash of a column that is not masked counts as masked")
	}
	if !cover(deriveRules(emailFixed, "  shop.accts.sha:\n    use: derive\n    from: email\n    via: [lower, sha256]")).Masked("shop", "accts", "sha", "") {
		t.Error("a hash of a masked column does not count as masked")
	}
}

// A derived column may be in the primary key, or in the unique key that orders
// the rows: the rows are compared and sorted on the derived value (B-231).
func TestDeriveOnTheKey(t *testing.T) {
	for _, tt := range []struct {
		table string
		index string
		parts []string
	}{
		{"keys", "PRIMARY", []string{"code"}},
		{"pairs", "PRIMARY", []string{"code", "src"}},
		{"uqkey", "uq_code", []string{"code"}},
	} {
		rules := deriveRules("  shop."+tt.table+".src:\n    use: hash_keep_shape", "  shop."+tt.table+".code:\n    use: derive\n    from: src\n    via: [upper]")
		plan, err := resolveRules(t, deriveCatalog(), rules, shapeSaltOf(t, shapeSalt))
		if err != nil {
			t.Fatalf("%s: Resolve: %v", tt.table, err)
		}
		cols := deriveColumns(deriveCatalog(), tt.table)

		parts, err := plan.Reorder("shop", tt.table, cols)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range parts {
			names = append(names, p.Column)
		}
		if !slices.Equal(names, tt.parts) {
			t.Errorf("%s: reorder by %v, want %v", tt.table, names, tt.parts)
		}
		checks, err := plan.Uniques("shop", tt.table, cols)
		if err != nil {
			t.Fatal(err)
		}
		if len(checks) != 1 || checks[0].Index != tt.index || !slices.Equal(checks[0].Columns, tt.parts) {
			t.Errorf("%s: checks = %+v", tt.table, checks)
		}

		// The source is another column of the key: the derived value is made from
		// what that column holds in the output, before anything is sorted.
		fn, err := plan.Table("shop", tt.table, cols)
		if err != nil {
			t.Fatal(err)
		}
		row := deriveRow(cols, map[string]*string{"code": new("old"), "src": new("alice")})
		if err := fn(row); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for i, c := range cols {
			got[c.Name] = string(row[i].Bytes())
		}
		if got["src"] == "alice" || got["code"] != strings.ToUpper(got["src"]) {
			t.Errorf("%s: src = %q, code = %q", tt.table, got["src"], got["code"])
		}
	}
}
