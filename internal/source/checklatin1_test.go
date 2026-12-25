package source

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/finding"
	"mysqldance/internal/sqlvalue"
)

func TestLatin1QueryReadsTheRowsWithNonASCIIBytes(t *testing.T) {
	s := &Snapshot{name: "shop"}
	q := s.latin1Query("orders", "`id`", []string{"a", "b"}, " ORDER BY `id`")
	want := "SELECT `id`, CAST(`a` AS BINARY), CAST(`b` AS BINARY) FROM `shop`.`orders`" +
		" WHERE CAST(`a` AS BINARY) <> CAST(CONVERT(`a` USING ascii) AS BINARY)" +
		" OR CAST(`b` AS BINARY) <> CAST(CONVERT(`b` USING ascii) AS BINARY) ORDER BY `id`"
	if q != want {
		t.Errorf("query:\n got %s\nwant %s", q, want)
	}
	if err := checkReadOnlyStatement(q); err != nil {
		t.Errorf("the query must pass the guard: %v", err)
	}
	countOnly := s.latin1Query("orders", "", []string{"a"}, "")
	if !strings.HasPrefix(countOnly, "SELECT CAST(`a` AS BINARY) FROM ") || strings.Contains(countOnly, "ORDER BY") {
		t.Errorf("count only: %s", countOnly)
	}
}

func TestLatin1TallyCountsOnlyNonASCIIValuesAndKeepsFiveExamples(t *testing.T) {
	var got latin1Tally
	// add returns the list for the name of the row only while it takes one, so
	// that no name is built for the other rows.
	add := func(v []byte, name string) {
		if keys := got.add(v); keys != nil {
			*keys = append(*keys, name)
		}
	}
	for _, v := range [][]byte{nil, []byte("plain"), {}} {
		if got.add(v) != nil {
			t.Errorf("%q takes no name", v)
		}
	}
	for i := range 7 {
		add([]byte("é"), fmt.Sprintf("valid %d", i))
		add([]byte{'a', 0xE9}, fmt.Sprintf("invalid %d", i))
	}
	if got.add([]byte("é")) != nil || got.add([]byte{0xE9}) != nil {
		t.Error("a full list takes no more names")
	}
	if got.valid != 8 || got.invalid != 8 {
		t.Errorf("valid %d, invalid %d; want 8 and 8", got.valid, got.invalid)
	}
	want := []string{"valid 0", "valid 1", "valid 2", "valid 3", "valid 4"}
	if !slices.Equal(got.validKeys, want) {
		t.Errorf("valid keys %q", got.validKeys)
	}
	want = []string{"invalid 0", "invalid 1", "invalid 2", "invalid 3", "invalid 4"}
	if !slices.Equal(got.invalidKeys, want) {
		t.Errorf("invalid keys %q", got.invalidKeys)
	}
}

func TestLatin1FindingClassifies(t *testing.T) {
	col := latin1Column{db: "shop", table: "t", column: "s"}
	opt := InspectOptions{Target: TargetSQLite}

	if f, ok := latin1Finding(col, latin1Tally{}, opt, "8.4.3"); ok {
		t.Errorf("no non-ASCII value gives no result: %+v", f)
	}

	f, ok := latin1Finding(col, latin1Tally{valid: 3, validKeys: []string{"key `id`=2", "key `id`=3"}}, opt, "8.4.3")
	if !ok || f.ID != "C12" || f.Severity != finding.Warn || f.Scope != finding.Column || f.Object != "t.s" {
		t.Fatalf("all valid: %+v", f)
	}
	for _, want := range []string{"3 value(s)", "all valid UTF-8", "real latin1", "key `id`=2; key `id`=3"} {
		if !strings.Contains(f.Message, want) {
			t.Errorf("all valid: %q lacks %q", f.Message, want)
		}
	}

	f, _ = latin1Finding(col, latin1Tally{valid: 3, invalid: 2,
		validKeys: []string{"key `id`=2"}, invalidKeys: []string{"key `id`=4"}}, opt, "8.4.3")
	if f.Severity != finding.Warn || len(f.Recommend) != 0 {
		t.Fatalf("mixed: %+v", f)
	}
	for _, want := range []string{"3 value(s)", "valid UTF-8 and 2", "real latin1", "key `id`=4"} {
		if !strings.Contains(f.Message, want) {
			t.Errorf("mixed: %q lacks %q", f.Message, want)
		}
	}
	if strings.Contains(f.Message, "key `id`=2") {
		t.Errorf("mixed shows the invalid rows only: %q", f.Message)
	}

	f, _ = latin1Finding(col, latin1Tally{invalid: 2, invalidKeys: []string{"key `id`=4"}}, opt, "8.4.3")
	if f.Severity != finding.Info || len(f.Recommend) != 0 || !strings.Contains(f.Message, "2 value(s)") {
		t.Errorf("all invalid: %+v", f)
	}
	if strings.Contains(f.Message, "key `id`") {
		t.Errorf("all invalid shows no example: %q", f.Message)
	}

	// A table whose key is not shown has counts only.
	f, _ = latin1Finding(col, latin1Tally{valid: 1}, opt, "8.4.3")
	if strings.Contains(f.Message, "example") {
		t.Errorf("no key, no example: %q", f.Message)
	}
}

func TestLatin1FindingRecommendsTheFlagOnlyWhereItWorks(t *testing.T) {
	const flag = "--latin1-as-utf8 shop.t.s"
	col := latin1Column{db: "shop", table: "t", column: "s"}
	valid := latin1Tally{valid: 1}
	for _, tt := range []struct {
		target, version string
		want            bool
	}{
		{TargetSQLite, "5.5.62", true},
		{TargetPostgres, "10.11.2-MariaDB", true},
		{TargetCockroachDB, "10.11.2-MariaDB", true},
		{TargetD1, "8.4.3", true},
		{TargetMySQL, "8.0.40", true},
		{"", "8.4.3", true},
		{TargetMySQL, "5.7.44", false},
		{TargetMySQL, "5.6.51", false},
		{TargetMySQL, "11.4.2-MariaDB", false},
		{TargetMySQL, "9.1.0", false},
		{"", "8.3.0", false},
	} {
		f, _ := latin1Finding(col, valid, InspectOptions{Target: tt.target}, tt.version)
		if f.Severity != finding.Warn {
			t.Errorf("%s %s: the severity does not depend on the target: %+v", tt.target, tt.version, f)
		}
		if got := slices.Contains(f.Recommend, flag); got != tt.want || (!tt.want && len(f.Recommend) > 0) {
			t.Errorf("target %q on %s: recommend %q, want the flag: %v", tt.target, tt.version, f.Recommend, tt.want)
		}
		// The flag can fail for --target mysql, and the message says so.
		mysql := tt.target == "" || tt.target == TargetMySQL
		for _, cause := range []string{"foreign key", "generated latin1 column"} {
			if got := strings.Contains(f.Message, cause); got != (mysql && tt.want) {
				t.Errorf("target %q on %s, %q: %q", tt.target, tt.version, cause, f.Message)
			}
		}
	}
}

func TestLatin1FindingDoesNotRecommendANameASpecCannotHold(t *testing.T) {
	for _, tt := range []struct {
		col  latin1Column
		want string
	}{
		{latin1Column{db: "shop", table: "a.b", column: "s"}, "--latin1-as-utf8 shop.a.b.s"},
		{latin1Column{db: "sh.op", table: "t", column: "s"}, ""},
		{latin1Column{db: "shop", table: "t", column: "s.x"}, ""},
		{latin1Column{db: "*", table: "t", column: "s"}, ""},
		{latin1Column{db: "shop", table: "*", column: "s"}, ""},
		{latin1Column{db: "shop", table: "t", column: "*"}, ""},
	} {
		f, _ := latin1Finding(tt.col, latin1Tally{valid: 1}, InspectOptions{Target: TargetSQLite}, "8.4.3")
		if tt.want == "" {
			if len(f.Recommend) != 0 || !strings.Contains(f.Message, "cannot name") {
				t.Errorf("%+v: %+v", tt.col, f)
			}
		} else if !slices.Equal(f.Recommend, []string{tt.want}) {
			t.Errorf("%+v: recommend %q, want %q", tt.col, f.Recommend, tt.want)
		}
	}
}

func TestLatin1ShownKey(t *testing.T) {
	cols := []columnRow{
		{name: "id", dataType: "int"},
		{name: "code", dataType: "varchar", charset: "latin1"},
		{name: "u", dataType: "varchar", charset: "utf8mb4"},
		{name: "g", dataType: "int", generated: true},
		{name: "s", dataType: "varchar", charset: "latin1"},
		{name: "no#", dataType: "int"},
		{name: "for update", dataType: "int"},
	}
	for _, tt := range []struct {
		name   string
		key    []string
		tagged []string
		want   bool
	}{
		{"int key", []string{"id"}, nil, true},
		{"composite key", []string{"u", "id"}, nil, true},
		{"no key", nil, nil, false},
		{"latin1 key", []string{"code"}, nil, false},
		{"latin1 column in the key", []string{"id", "code"}, nil, false},
		{"generated key", []string{"g"}, nil, false},
		{"key column the account cannot see", []string{"hidden"}, nil, false},
		{"mask tag on the key", []string{"id"}, []string{"id"}, false},
		{"mask tag on a target", []string{"id"}, []string{"s"}, false},
		{"mask tag elsewhere", []string{"id"}, []string{"u"}, true},
		{"key name with a comment mark", []string{"no#"}, nil, true},
		{"key name that reads as a locking SELECT", []string{"for update"}, nil, true},
	} {
		tagged := map[string]bool{}
		for _, c := range tt.tagged {
			tagged[c] = true
		}
		got := shownKey(tt.key, cols, []string{"s"}, tagged)
		if (len(got) > 0) != tt.want || (tt.want && len(got) != len(tt.key)) {
			t.Errorf("%s: %+v, want shown: %v", tt.name, got, tt.want)
		}
	}
}

// The recommendation is pasted into a shell: a name that the shell would read is
// quoted, and a name with a control or format character is not recommended.
func TestLatin1FindingQuotesTheRecommendationForAShell(t *testing.T) {
	for _, tt := range []struct{ table, want string }{
		{"a-b_1", "--latin1-as-utf8 shop.a-b_1.s"},
		{"表", "--latin1-as-utf8 shop.表.s"},
		{"a b", "--latin1-as-utf8 'shop.a b.s'"},
		{"t;id", "--latin1-as-utf8 'shop.t;id.s'"},
		{"$(id)`x`", "--latin1-as-utf8 'shop.$(id)`x`.s'"},
		{"a'|b", `--latin1-as-utf8 'shop.a'\''|b.s'`},
		// They do not print, but they are neither control nor format characters.
		{"a\u3000b", "--latin1-as-utf8 'shop.a\u3000b.s'"},
		{"a\u00a0b", "--latin1-as-utf8 'shop.a\u00a0b.s'"},
		{"a\ue000b", "--latin1-as-utf8 'shop.a\ue000b.s'"},
		{"a\u2028b", ""},
		{"a\tb", ""},
		{"a\x1bb", ""},
		{"a\nb", ""},
		{"a\u202eb", ""},
	} {
		col := latin1Column{db: "shop", table: tt.table, column: "s"}
		f, _ := latin1Finding(col, latin1Tally{valid: 1}, InspectOptions{Target: TargetSQLite}, "8.4.3")
		if tt.want == "" {
			if len(f.Recommend) != 0 || !strings.Contains(f.Message, "control or format character") {
				t.Errorf("%q: %+v", tt.table, f)
			}
		} else if !slices.Equal(f.Recommend, []string{tt.want}) {
			t.Errorf("%q: recommend %q, want %q", tt.table, f.Recommend, tt.want)
		}
	}
}

// A key column with unassigned codes takes one more item (B-233, B-238), so the
// columns after it must not shift.
func TestLatin1RowNameSkipsTheCheckItems(t *testing.T) {
	ti := TableInfo{Name: "t", OrderBy: []string{"a", "id"}, Columns: []sqlvalue.Column{
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "cp932"},
		{Name: "id", TypeName: "INT"},
	}}
	l := newCellLayout(ti.Columns)
	copy(l.raw, []sql.RawBytes{sql.RawBytes("k"), nil, sql.RawBytes("7")})
	got, err := latin1RowName(ti, l, make([]sqlvalue.Value, 2))
	if err != nil {
		t.Fatal(err)
	}
	if want := "key `a`='k', `id`=7"; got != want {
		t.Errorf("latin1RowName = %q, want %q", got, want)
	}
}
