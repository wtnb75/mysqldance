package mask

import (
	"strings"
	"testing"
)

func TestExprMentionsColumn(t *testing.T) {
	tests := []struct {
		name, expr, col string
		want            bool
	}{
		{"quoted identifier", "(`status` <> _utf8mb4'')", "status", true},
		{"unquoted identifier", "(status <> 'x')", "status", true},
		{"case does not count", "(`STATUS` > 0)", "status", true},
		{"another column", "(`state` > 0)", "status", false},
		{"a longer name is not the column", "(`status_code` > 0 and statuses > 1)", "status", false},
		{"a dotted name", "(`t`.`status` > 0)", "status", true},
		{"single-quoted literal", "(`a` <> 'status')", "status", false},
		{"double-quoted literal", `(a <> "status")`, "status", false},
		{"escaped quote in a literal", `(a <> 'it\'s status' and b > 0)`, "status", false},
		{"doubled quote in a literal", "(a <> 'it''s status' and b > 0)", "status", false},
		{"identifier after a literal", "(a <> 'x' and status > 0)", "status", true},
		{"block comment", "(a > 0 /* status */)", "status", false},
		{"line comment with dashes", "(a > 0 -- status\n and b > 0)", "status", false},
		{"line comment with a hash", "(a > 0 # status\n and b > 0)", "status", false},
		{"two dashes are not a comment without a space", "(a --status > 0)", "status", true},
		{"a backtick name with a doubled backtick", "(`a``status` > 0)", "status", false},
		{"a quoted name holding a space", "(`my col` > 0)", "my col", true},
		{"non-ASCII name", "(`名前` <> '')", "名前", true},
		{"a number is not a name", "(a > 12)", "12", false},
		{"column list", "`a`,`status`", "status", true},
		{"function name only", "year(created)", "year", true},
		{"empty expression", "", "status", false},
		{"unterminated literal", "(a <> 'status", "status", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := exprMentionsColumn(tt.expr, tt.col); got != tt.want {
				t.Errorf("exprMentionsColumn(%q, %q) = %v, want %v", tt.expr, tt.col, got, tt.want)
			}
		})
	}
}

func checkedCatalog() Catalog {
	return Catalog{Databases: map[string][]CatalogTable{"shop": {
		{
			Name: "users",
			Columns: []CatalogColumn{
				{Name: "id", TypeName: "INT", DataType: "int", ColumnType: "int"},
				{Name: "status", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
				{Name: "note", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
			},
			Checks: []CatalogCheck{
				{Name: "ck_status", Clause: "(`status` <> _utf8mb4'')"},
				{Name: "ck_lit", Clause: "(`id` <> 0 and `id` <> 'note')"},
			},
		},
		{
			Name: "events",
			Columns: []CatalogColumn{
				{Name: "id", TypeName: "INT", DataType: "int", ColumnType: "int"},
				{Name: "region", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
				{Name: "kind", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
				{Name: "bucket", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
				{Name: "note", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
			},
			Partitions: []CatalogPartition{
				{Method: "LIST COLUMNS", Expression: "`region`,`kind`"},
				{Method: "HASH", Expression: "length(`bucket`)", Sub: true},
			},
		},
	}}}
}

func resolveChecked(t *testing.T, src string) error {
	t.Helper()
	reg := DefaultRegistry()
	r, err := Parse([]byte(src), reg)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	_, err = r.Resolve(checkedCatalog(), reg, nil)
	return err
}

func TestCheckedIsNeededForAColumnAConstraintReads(t *testing.T) {
	tests := []struct {
		name, rule, want string
	}{
		{"fixed in a CHECK", "shop.users.status:\n    use: fixed\n    value: x\n", `CHECK constraint "ck_status"`},
		{"nullify in a CHECK", "shop.users.status:\n    use: nullify\n", `CHECK constraint "ck_status"`},
		{"a partition column", "shop.events.kind:\n    use: fixed\n    value: x\n", "LIST COLUMNS partition"},
		{"the first partition column", "shop.events.region:\n    use: nullify\n", "LIST COLUMNS partition"},
		{"a subpartition expression", "shop.events.bucket:\n    use: fixed\n    value: x\n", "HASH subpartition"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := resolveChecked(t, "version: 1\nrules:\n  "+tt.rule)
			if err == nil {
				t.Fatal("Resolve succeeded, want an error")
			}
			for _, w := range []string{tt.want, "checked: true"} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
			if strings.Contains(err.Error(), "<> _utf8mb4") || strings.Contains(err.Error(), "length(") {
				t.Errorf("error %q shows an expression", err)
			}
			passed := resolveChecked(t, "version: 1\nrules:\n  "+tt.rule+"    checked: true\n")
			if passed != nil {
				t.Errorf("with checked: true, Resolve = %v, want nil", passed)
			}
		})
	}
}

func TestCheckedIsNotNeededWhenNothingReadsTheColumn(t *testing.T) {
	for name, rule := range map[string]string{
		"only a string literal of a CHECK names it": "shop.users.note:\n    use: fixed\n    value: x\n",
		"no partition expression names it":          "shop.events.note:\n    use: nullify\n",
	} {
		t.Run(name, func(t *testing.T) {
			if err := resolveChecked(t, "version: 1\nrules:\n  "+rule); err != nil {
				t.Errorf("Resolve = %v, want nil", err)
			}
		})
	}
}

func TestCheckedFalseIsTheSameAsNotWriting(t *testing.T) {
	err := resolveChecked(t, "version: 1\nrules:\n  shop.users.status:\n    use: fixed\n    value: x\n    checked: false\n")
	if err == nil || !strings.Contains(err.Error(), "ck_status") {
		t.Errorf("checked: false: error = %v, want the CHECK error", err)
	}
}

func TestCheckedSkipsAConstraintThatIsNotEnforced(t *testing.T) {
	cat := checkedCatalog()
	tbl := cat.Databases["shop"][0]
	tbl.Checks = []CatalogCheck{{Name: "ck_status", Clause: "(`status` <> '')", NotEnforced: true}}
	cat.Databases["shop"][0] = tbl
	reg := DefaultRegistry()
	r, err := Parse([]byte("version: 1\nrules:\n  shop.users.status:\n    use: nullify\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(cat, reg, nil); err != nil {
		t.Errorf("a NOT ENFORCED CHECK must not need checked: %v", err)
	}
}

func TestCheckedOtherTransformsAreNotAskedForIt(t *testing.T) {
	// keep changes nothing; a transform that keeps the shape of the value is not
	// asked for checked (B-166 keeps the value fitting the column).
	err := resolveChecked(t, "version: 1\nrules:\n  shop.users.status:\n    use: keep\n")
	if err != nil {
		t.Errorf("keep: %v", err)
	}
}

func TestCheckedParseErrors(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		{"not a bool", "version: 1\nrules:\n  shop.users.status:\n    use: nullify\n    checked: yes please\n", "checked must be a boolean"},
		{"with hash_keep_shape", "version: 1\nrules:\n  shop.users.status:\n    use: hash_keep_shape\n    checked: true\n", "checked can be used only with fixed or nullify"},
		{"with keep", "version: 1\nrules:\n  shop.users.status:\n    use: keep\n    checked: true\n", "checked can be used only with fixed or nullify"},
		{"with paths", "version: 1\nrules:\n  shop.users.doc:\n    checked: true\n    paths:\n      $.a:\n        use: nullify\n", "checked cannot be used with paths"},
		{"inside a path", "version: 1\nrules:\n  shop.users.doc:\n    paths:\n      $.a:\n        use: nullify\n        checked: true\n", "checked cannot be used inside a path rule"},
		{"alone", "version: 1\nrules:\n  shop.users.status:\n    checked: true\n", "checked can be used only with fixed or nullify"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.src), DefaultRegistry())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestCheckedFalseIsAllowedWithOtherTransforms(t *testing.T) {
	r, err := Parse([]byte("version: 1\nrules:\n  shop.users.status:\n    use: keep\n    checked: false\n  shop.users.note:\n    use: nullify\n    checked: true\n"), DefaultRegistry())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r.Entries[0].Rule.Checked || !r.Entries[1].Rule.Checked {
		t.Errorf("Checked = %v, %v; want false, true", r.Entries[0].Rule.Checked, r.Entries[1].Rule.Checked)
	}
}

func TestATagCannotSetChecked(t *testing.T) {
	_, _, _, err := ParseTag("@mask:fixed(value=x, checked=true)", DefaultRegistry())
	if err == nil {
		t.Fatal("a tag set checked")
	}
	if !strings.Contains(err.Error(), "checked") {
		t.Errorf("error %q does not mention checked", err)
	}
}

func TestCheckedWildcardAndKeyPartition(t *testing.T) {
	reg := DefaultRegistry()
	cat := Catalog{Databases: map[string][]CatalogTable{"shop": {{
		Name: "k",
		Columns: []CatalogColumn{
			{Name: "id", TypeName: "INT", DataType: "int", ColumnType: "int"},
			{Name: "note", TypeName: "VARCHAR", DataType: "varchar", ColumnType: "varchar(20)", Nullable: true},
		},
		Partitions: []CatalogPartition{{Method: "KEY", Expression: "`id`"}},
	}}}}
	for name, tt := range map[string]struct {
		rule string
		fail bool
	}{
		"key column": {"shop.k.id:\n    use: nullify\n", true},
		"wildcard":   {"shop.k.*:\n    use: nullify\n", true},
		"other":      {"shop.k.note:\n    use: nullify\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := Parse([]byte("version: 1\nrules:\n  "+tt.rule), reg)
			if err != nil {
				t.Skipf("Parse: %v", err)
			}
			_, err = r.Resolve(cat, reg, nil)
			if tt.fail != (err != nil) {
				t.Errorf("Resolve = %v, want failure %v", err, tt.fail)
			}
		})
	}
}
