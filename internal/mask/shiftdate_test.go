package mask

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"mysqldance/internal/sqlvalue"
)

func shiftDateCatalog() Catalog {
	gen := col("gdate", "DATE", "date", "date", "", true)
	gen.Generated = true
	return Catalog{Databases: map[string][]CatalogTable{
		"shop": {
			{
				Name: "people",
				Columns: []CatalogColumn{
					col("id", "INT", "int", "int", "", false),
					col("born", "DATE", "date", "date", "", true),
					col("d2", "DATE", "date", "date", "", true),
					col("seen", "DATETIME", "datetime", "datetime", "", true),
					col("seen3", "DATETIME", "datetime(3)", "datetime", "", true),
					col("stamp", "TIMESTAMP", "timestamp", "timestamp", "", true),
					col("stamp6", "TIMESTAMP", "timestamp(6)", "timestamp", "", true),
					col("grp", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", true),
					col("code", "INT", "int", "int", "", true),
					col("ti", "TIME", "time", "time", "", true),
					col("yr", "YEAR", "year", "year", "", true),
					col("j", "JSON", "json", "json", "", true),
					gen,
				},
				OrderBy: []string{"id"},
				Indexes: []CatalogIndex{
					{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
					{Name: "uq_born", Unique: true, Columns: []string{"born"}},
				},
			},
			{
				Name: "other",
				Columns: []CatalogColumn{
					col("id", "INT", "int", "int", "", false),
					col("grp", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", true),
					col("d", "DATE", "date", "date", "", true),
				},
				OrderBy: []string{"id"},
				Indexes: []CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
			},
		},
	}}
}

func shiftDateRules(entry, extra string) string {
	return "version: 1\nrules:\n  " + entry + ":\n    use: shift_date\n" + extra
}

func shiftDateCols(table string) []sqlvalue.Column {
	tbl := shiftDateCatalog().Databases["shop"][0]
	if table == "other" {
		tbl = shiftDateCatalog().Databases["shop"][1]
	}
	var out []sqlvalue.Column
	for _, c := range tbl.Columns {
		if c.Generated {
			continue
		}
		out = append(out, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName, CharacterSet: c.CharacterSet})
	}
	return out
}

func resolveShiftDate(t *testing.T, salt *Salt, src string) (*Plan, error) {
	t.Helper()
	reg := DefaultRegistry()
	r, err := Parse([]byte(src), reg)
	if err != nil {
		return nil, err
	}
	return r.Resolve(shiftDateCatalog(), reg, salt)
}

func applyShiftDate(t *testing.T, plan *Plan, table string, vals map[string]any) (map[string]sqlvalue.Value, error) {
	t.Helper()
	cols := shiftDateCols(table)
	fn, err := plan.Table("shop", table, cols)
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	row := make([]sqlvalue.Value, len(cols))
	for i, c := range cols {
		row[i] = sqlvalue.NewValue(c.TypeName, nil, true)
	}
	for name, v := range vals {
		idx := -1
		for i, c := range cols {
			if c.Name == name {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("no column %q in %s", name, table)
		}
		switch v := v.(type) {
		case nil:
			row[idx] = sqlvalue.NewValue(cols[idx].TypeName, nil, true)
		case string:
			row[idx] = sqlvalue.NewValue(cols[idx].TypeName, []byte(v), false)
		default:
			t.Fatalf("value for %s is %T, want string or nil", name, v)
		}
	}
	if err := fn(row); err != nil {
		return nil, err
	}
	out := make(map[string]sqlvalue.Value, len(cols))
	for i, c := range cols {
		out[c.Name] = row[i]
	}
	return out, nil
}

// shiftDateOffset is the offset the transform chooses, computed here from the
// documented HMAC so the tests can check the exact day a value moves.
func shiftDateOffset(t *testing.T, salt *Salt, days int64, src string) int64 {
	t.Helper()
	m := hmac.New(sha256.New, DeriveKey(*salt, "shift_date", 1))
	_, _ = m.Write([]byte(src))
	sum := m.Sum(nil)
	u := binary.BigEndian.Uint64(sum[:8])
	return int64(u%uint64(2*days+1)) - days
}

// addDaysUTC adds offset days to the date part of s (a date or datetime text)
// and keeps the rest of s, as shift_date must.
func addDaysUTC(t *testing.T, s string, offset int64) string {
	t.Helper()
	d, err := time.Parse("2006-01-02", s[:10])
	if err != nil {
		t.Fatalf("bad date in %q: %v", s, err)
	}
	return d.AddDate(0, 0, int(offset)).Format("2006-01-02") + s[10:]
}

func TestShiftDateIsRegistered(t *testing.T) {
	tr, ok := DefaultRegistry().Lookup("shift_date")
	if !ok {
		t.Fatal("shift_date is not registered")
	}
	if tr.Version != 1 || !tr.NeedsSalt || !tr.BreaksKeys || !tr.UniqueChecked || !tr.NoDomain || tr.ColumnArg != "by" {
		t.Errorf("transform = %+v", tr)
	}
	if len(tr.Args) != 2 || tr.Args[0].Name != "days" || tr.Args[0].Kind != ArgInt || !tr.Args[0].Required ||
		tr.Args[1].Name != "by" || tr.Args[1].Kind != ArgString || tr.Args[1].Required {
		t.Errorf("args = %+v", tr.Args)
	}
	if tr.BuildLeaf != nil {
		t.Error("shift_date must not be usable under a JSON path")
	}
}

func TestShiftDateColumnTypes(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, c := range []string{"born", "d2", "seen", "seen3", "stamp", "stamp6"} {
		if _, err := resolveShiftDate(t, salt, shiftDateRules("shop.people."+c, "    days: 2\n")); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
	for _, c := range []string{"grp", "code", "ti", "yr", "j"} {
		_, err := resolveShiftDate(t, salt, shiftDateRules("shop.people."+c, "    days: 2\n"))
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "does not apply") {
			t.Errorf("%s: err = %v", c, err)
		}
	}
	src := "version: 1\nrules:\n  shop.people.j:\n    paths:\n      $.d:\n        use: shift_date\n        days: 2\n"
	if _, err := resolveShiftDate(t, salt, src); err == nil || !strings.Contains(err.Error(), "cannot be used on a JSON path") {
		t.Errorf("under paths: err = %v", err)
	}
}

func TestShiftDateArgumentsAndBy(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, extra := range []string{
		"", "    days: 0\n", "    days: -1\n", "    days: 1.5\n", "    days: true\n",
		"    days: abc\n", "    days: 100000000000000000000\n", "    days: 4611686018427387904\n",
	} {
		if _, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", extra)); err == nil {
			t.Errorf("days %q was accepted", extra)
		}
	}
	for _, extra := range []string{"    by: 12\n", "    by: [grp]\n", "    by: true\n"} {
		if _, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 2\n"+extra)); err == nil {
			t.Errorf("by %q was accepted", extra)
		}
	}
	for _, extra := range []string{
		"    by: \"\"\n", "    by: nope\n", "    by: gdate\n", "    by: born\n",
	} {
		if _, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 2\n"+extra)); err == nil {
			t.Errorf("by %q was accepted", extra)
		}
	}
	for _, extra := range []string{"    domain: d\n", "    when: id > 1\n", "    on_null: keep\n", "    on_collision: error\n"} {
		if _, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 2\n"+extra)); err == nil {
			t.Errorf("%q was accepted", extra)
		}
	}
	if _, err := resolveShiftDate(t, nil, shiftDateRules("shop.people.born", "    days: 2\n")); err == nil || !strings.Contains(err.Error(), "needs a salt") {
		t.Errorf("no salt: err = %v", err)
	}
}

func TestShiftDateMovesWithinDaysAndKeepsTime(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	const days = 15
	cases := []struct {
		col   string
		types []string
		vals  []string
	}{
		{"born", []string{"2024-02-28", "2024-01-01", "1990-05-17", "2026-05-17"}, nil},
		{"seen", []string{"2024-02-29 12:34:56", "2020-12-31 23:59:59"}, nil},
		{"seen3", []string{"2024-02-29 12:34:56.789", "2020-12-31 23:59:59.001"}, nil},
		{"stamp", []string{"2024-02-29 12:34:56", "2020-12-31 23:59:59"}, nil},
		{"stamp6", []string{"2024-02-29 12:34:56.123456", "2020-12-31 23:59:59.000001"}, nil},
	}
	for _, tc := range cases {
		plan, err := resolveShiftDate(t, salt, shiftDateRules("shop.people."+tc.col, "    days: 15\n"))
		if err != nil {
			t.Fatal(err)
		}
		moved := 0
		for _, in := range tc.types {
			out1, err := applyShiftDate(t, plan, "people", map[string]any{tc.col: in})
			if err != nil {
				t.Fatalf("%s %q: %v", tc.col, in, err)
			}
			got := string(out1[tc.col].Bytes())
			offset := shiftDateOffset(t, salt, days, in)
			want := addDaysUTC(t, in, offset)
			if got != want {
				t.Errorf("%s %q -> %q, want %q (offset %d)", tc.col, in, got, want, offset)
			}
			if len(got) != len(in) {
				t.Errorf("%s %q -> %q changed the length", tc.col, in, got)
			}
			if len(got) > 10 && got[10:] != in[10:] {
				t.Errorf("%s %q -> %q changed the time", tc.col, in, got)
			}
			if got != in {
				moved++
			}
			again, err := applyShiftDate(t, plan, "people", map[string]any{tc.col: in})
			if err != nil || string(again[tc.col].Bytes()) != got {
				t.Errorf("%s %q is not deterministic", tc.col, in)
			}
		}
		if moved == 0 {
			t.Errorf("%s: no value moved", tc.col)
		}
	}
}

func TestShiftDateKeyAndColumns(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	other := shapeSaltOf(t, "another-salt-0123456789")
	const in = "2024-03-05"
	plan1, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan2, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan3, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.d2", "    days: 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan4, err := resolveShiftDate(t, salt, shiftDateRules("shop.other.d", "    days: 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	planOther, err := resolveShiftDate(t, other, shiftDateRules("shop.people.born", "    days: 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := applyShiftDate(t, plan1, "people", map[string]any{"born": in})
	b, _ := applyShiftDate(t, plan2, "people", map[string]any{"born": in})
	c, _ := applyShiftDate(t, plan3, "people", map[string]any{"d2": in})
	d, _ := applyShiftDate(t, plan4, "other", map[string]any{"d": in})
	e, _ := applyShiftDate(t, planOther, "people", map[string]any{"born": in})
	got := []string{string(a["born"].Bytes()), string(b["born"].Bytes()), string(c["d2"].Bytes()), string(d["d"].Bytes())}
	for _, s := range got[1:] {
		if s != got[0] {
			t.Errorf("one value gave different outputs in different places: %q", got)
		}
	}
	// The same salt in another context or another salt must change at least one
	// offset (the output cannot always coincide).
	differs := false
	for _, v := range []string{"2024-03-05", "2001-07-17", "1999-12-31", "2026-01-02", "2011-11-11"} {
		base, _ := applyShiftDate(t, plan1, "people", map[string]any{"born": v})
		o, _ := applyShiftDate(t, planOther, "people", map[string]any{"born": v})
		if string(base["born"].Bytes()) != string(o["born"].Bytes()) {
			differs = true
			break
		}
	}
	if !differs {
		t.Error("another salt gave the same output for every value")
	}
	if string(e["born"].Bytes()) == "" {
		t.Error("another salt gave no value")
	}
}

func TestShiftDateContext(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	ca, cb := withContext(t, "staging-a"), withContext(t, "staging-b")
	plan1, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 20\n"))
	if err != nil {
		t.Fatal(err)
	}
	pa, err := resolveShiftDate(t, ca, shiftDateRules("shop.people.born", "    days: 20\n"))
	if err != nil {
		t.Fatal(err)
	}
	pb, err := resolveShiftDate(t, cb, shiftDateRules("shop.people.born", "    days: 20\n"))
	if err != nil {
		t.Fatal(err)
	}
	// A context changes the width; the same context and the same by value still
	// give the same width in another column and table (NoDomain).
	pa2, err := resolveShiftDate(t, ca, shiftDateRules("shop.other.d", "    days: 20\n"))
	if err != nil {
		t.Fatal(err)
	}
	diff := false
	for _, in := range []string{"2024-03-05", "2001-07-17", "1999-12-31", "2026-01-02"} {
		base, _ := applyShiftDate(t, plan1, "people", map[string]any{"born": in})
		a, _ := applyShiftDate(t, pa, "people", map[string]any{"born": in})
		b, _ := applyShiftDate(t, pb, "people", map[string]any{"born": in})
		aOther, _ := applyShiftDate(t, pa2, "other", map[string]any{"d": in})
		if string(a["born"].Bytes()) != string(aOther["d"].Bytes()) {
			t.Errorf("context a gave %q in people and %q in other", a["born"].Bytes(), aOther["d"].Bytes())
		}
		if string(a["born"].Bytes()) != string(base["born"].Bytes()) || string(a["born"].Bytes()) != string(b["born"].Bytes()) {
			diff = true
		}
	}
	if !diff {
		t.Error("a mask context did not change any width")
	}
}

func TestShiftDateBy(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	const days = 20
	byVal := "user-7"
	offset := shiftDateOffset(t, salt, days, byVal)

	planBorn, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 20\n    by: grp\n"))
	if err != nil {
		t.Fatal(err)
	}
	planD2, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.d2", "    days: 20\n    by: grp\n"))
	if err != nil {
		t.Fatal(err)
	}
	planOther, err := resolveShiftDate(t, salt, shiftDateRules("shop.other.d", "    days: 20\n    by: grp\n"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		plan  *Plan
		table string
		col   string
		in    string
	}{
		{planBorn, "people", "born", "2024-01-01"},
		{planD2, "people", "d2", "2024-06-15"},
		{planOther, "other", "d", "2024-12-20"},
	}
	for _, tc := range cases {
		out, err := applyShiftDate(t, tc.plan, tc.table, map[string]any{tc.col: tc.in, "grp": byVal})
		if err != nil {
			t.Fatalf("%s: %v", tc.col, err)
		}
		got := string(out[tc.col].Bytes())
		want := addDaysUTC(t, tc.in, offset)
		if got != want {
			t.Errorf("%s with by %q -> %q, want %q (offset %d)", tc.col, byVal, got, want, offset)
		}
	}

	// by NULL: the shifted value itself chooses the offset (the same as no by).
	planNoBy, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 20\n"))
	if err != nil {
		t.Fatal(err)
	}
	const own = "2024-05-17"
	noBy, err := applyShiftDate(t, planNoBy, "people", map[string]any{"born": own})
	if err != nil {
		t.Fatal(err)
	}
	nullBy, err := applyShiftDate(t, planBorn, "people", map[string]any{"born": own, "grp": nil})
	if err != nil {
		t.Fatal(err)
	}
	ownOffset := shiftDateOffset(t, salt, days, own)
	want := addDaysUTC(t, own, ownOffset)
	if string(noBy["born"].Bytes()) != want || string(nullBy["born"].Bytes()) != want {
		t.Errorf("by NULL: no by %q, by NULL %q, want %q", noBy["born"].Bytes(), nullBy["born"].Bytes(), want)
	}

	// The by column also has a rule: the value before its rule is used.
	planMaskedBy, err := resolveShiftDate(t, salt, "version: 1\nrules:\n  shop.people.born:\n    use: shift_date\n    days: 20\n    by: grp\n  shop.people.grp:\n    use: fixed\n    value: masked-group\n")
	if err != nil {
		t.Fatal(err)
	}
	out, err := applyShiftDate(t, planMaskedBy, "people", map[string]any{"born": "2024-01-01", "grp": byVal})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out["born"].Bytes()), addDaysUTC(t, "2024-01-01", offset); got != want {
		t.Errorf("by with its own rule -> %q, want %q (pre-transform by %q)", got, want, byVal)
	}
	if got := string(out["grp"].Bytes()); got != "masked-group" {
		t.Errorf("by column output = %q, want masked-group", got)
	}
}

func TestShiftDateZeroAndNull(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, tc := range []struct{ col, in string }{
		{"born", "0000-00-00"},
		{"seen", "0000-00-00 00:00:00"},
		{"seen3", "0000-00-00 00:00:00.000"},
		{"stamp", "0000-00-00 00:00:00"},
		{"stamp6", "0000-00-00 00:00:00.000000"},
	} {
		plan, err := resolveShiftDate(t, salt, shiftDateRules("shop.people."+tc.col, "    days: 20\n"))
		if err != nil {
			t.Fatal(err)
		}
		out, err := applyShiftDate(t, plan, "people", map[string]any{tc.col: tc.in})
		if err != nil {
			t.Fatalf("%s %q: %v", tc.col, tc.in, err)
		}
		if got := string(out[tc.col].Bytes()); got != tc.in {
			t.Errorf("%s zero date %q became %q", tc.col, tc.in, got)
		}
		out, err = applyShiftDate(t, plan, "people", map[string]any{tc.col: nil})
		if err != nil || !out[tc.col].IsNull() {
			t.Errorf("%s NULL: %v, %v", tc.col, out[tc.col], err)
		}
	}
}

func TestShiftDateInvalidValues(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	cases := []struct {
		col string
		bad []string
	}{
		{"born", []string{"", "0000-01-01", "2020-00-10", "2020-01-00", "2020-00-00", "0000-00-10", "0000-01-00", "2023-02-29", "2020-13-01", "2020-01-32", "abc", "2020-1-1", "2020-01-01 00:00:00"}},
		{"seen", []string{"", "2020-01-01", "0000-00-00 12:00:00", "0000-00-00 00:00:00.000001", "2020-00-10 00:00:00", "2020-01-00 00:00:00", "0000-00-10 00:00:00", "0000-01-00 00:00:00", "2024-02-30 00:00:00", "2024-02-29 24:00:00", "2024-02-29 12:60:00", "2024-02-29 12:00:60", "2024-02-29 12:00:00.", "2024-02-29 12:00:00.1234567", "2024-02-29T12:00:00", "x"}},
		{"stamp", []string{"2020-00-10 00:00:00", "2024-02-29 12:00:00.1234567", "not a timestamp"}},
	}
	for _, tc := range cases {
		plan, err := resolveShiftDate(t, salt, shiftDateRules("shop.people."+tc.col, "    days: 5\n"))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range tc.bad {
			_, err := applyShiftDate(t, plan, "people", map[string]any{tc.col: in})
			if err == nil {
				t.Errorf("%s %q was accepted", tc.col, in)
				continue
			}
			if !strings.Contains(err.Error(), `"`+tc.col+`"`) {
				t.Errorf("%s %q: error lacks the column: %v", tc.col, in, err)
			}
			if in != "" && strings.Contains(err.Error(), in) {
				t.Errorf("%s %q: error holds the value: %v", tc.col, in, err)
			}
		}
	}
}

func TestShiftDateRangeErrors(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	const days = 5
	// Find by values that give a positive and a negative offset.
	var posBy, negBy string
	for i := 0; i < 200 && (posBy == "" || negBy == ""); i++ {
		v := string(rune('a'+i%26)) + strings.Repeat("x", i/26)
		off := shiftDateOffset(t, salt, days, v)
		if off > 0 && posBy == "" {
			posBy = v
		}
		if off < 0 && negBy == "" {
			negBy = v
		}
	}
	if posBy == "" || negBy == "" {
		t.Fatalf("no by values with both signs: pos=%q neg=%q", posBy, negBy)
	}
	rules := func() string {
		return "version: 1\nrules:\n  shop.people.born:\n    use: shift_date\n    days: 5\n    by: grp\n"
	}
	planDate, err := resolveShiftDate(t, salt, rules())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyShiftDate(t, planDate, "people", map[string]any{"born": "9999-12-31", "grp": posBy}); err == nil ||
		!strings.Contains(err.Error(), "out of the range") || strings.Contains(err.Error(), "9999-12-31") {
		t.Errorf("upper date limit: err = %v", err)
	}
	if _, err := applyShiftDate(t, planDate, "people", map[string]any{"born": "1000-01-01", "grp": negBy}); err == nil ||
		!strings.Contains(err.Error(), "out of the range") || strings.Contains(err.Error(), "1000-01-01") {
		t.Errorf("lower date limit: err = %v", err)
	}
	// Leap day and year boundary arithmetic stays valid.
	out, err := applyShiftDate(t, planDate, "people", map[string]any{"born": "2024-02-28", "grp": posBy})
	if err != nil {
		t.Fatal(err)
	}
	want := addDaysUTC(t, "2024-02-28", shiftDateOffset(t, salt, days, posBy))
	if got := string(out["born"].Bytes()); got != want {
		t.Errorf("leap boundary: %q, want %q", got, want)
	}

	// TIMESTAMP range: 1970-01-01 00:00:01 to 2038-01-19 03:14:07 UTC, and no
	// nonzero fraction on the last second.
	planStamp, err := resolveShiftDate(t, salt, "version: 1\nrules:\n  shop.people.stamp:\n    use: shift_date\n    days: 5\n    by: grp\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyShiftDate(t, planStamp, "people", map[string]any{"stamp": "2038-01-19 03:14:07", "grp": posBy}); err == nil ||
		!strings.Contains(err.Error(), "out of the range") {
		t.Errorf("upper timestamp limit: err = %v", err)
	}
	if _, err := applyShiftDate(t, planStamp, "people", map[string]any{"stamp": "1970-01-01 00:00:01", "grp": negBy}); err == nil ||
		!strings.Contains(err.Error(), "out of the range") {
		t.Errorf("lower timestamp limit: err = %v", err)
	}
	var zeroBy string
	for i := 0; i < 200 && zeroBy == ""; i++ {
		v := string(rune('a'+i%26)) + strings.Repeat("y", i/26)
		if shiftDateOffset(t, salt, days, v) == 0 {
			zeroBy = v
		}
	}
	if zeroBy == "" {
		t.Fatal("no by value with offset 0")
	}
	if _, err := applyShiftDate(t, planStamp, "people", map[string]any{"stamp": "2038-01-19 03:14:07.000001", "grp": zeroBy}); err == nil ||
		!strings.Contains(err.Error(), "out of the range") {
		t.Errorf("fraction at the last second: err = %v", err)
	}
	if out, err := applyShiftDate(t, planStamp, "people", map[string]any{"stamp": "2038-01-19 03:14:07.000000", "grp": zeroBy}); err != nil ||
		string(out["stamp"].Bytes()) != "2038-01-19 03:14:07.000000" {
		t.Errorf("zero fraction at the last second: %v, %v", out["stamp"].Bytes(), err)
	}
	// DATE does not go past its own range even when the time part would be in
	// the TIMESTAMP range.
	if _, err := applyShiftDate(t, planDate, "people", map[string]any{"born": "9999-12-31", "grp": posBy}); err == nil {
		t.Error("a DATE past 9999-12-31 was accepted")
	}
}

func TestShiftDateRefusesMovedByColumn(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	plan, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 2\n    by: grp\n"))
	if err != nil {
		t.Fatal(err)
	}
	cols := shiftDateCols("people")
	// Drop a column after born but before grp: born stays at its position while
	// grp does not.
	moved := append(append([]sqlvalue.Column{}, cols[:2]...), cols[3:]...)
	if _, err := plan.Table("shop", "people", moved); err == nil || !strings.Contains(err.Error(), "column it reads") {
		t.Fatalf("moved by column: err = %v", err)
	}
}

func TestShiftDateUniqueAndMaskValue(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	plan, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 2\n"))
	if err != nil {
		t.Fatalf("shift_date on a UNIQUE column: %v", err)
	}
	cols := shiftDateCols("people")
	checks, err := plan.Uniques("shop", "people", cols)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range checks {
		if c.Index == "uq_born" {
			found = true
			if len(c.Columns) != 1 || c.Columns[0] != "born" || len(c.Positions) != 1 || c.Positions[0] != 1 {
				t.Errorf("unique check = %+v", c)
			}
		}
	}
	if !found {
		t.Errorf("the UNIQUE index is not checked: %+v", checks)
	}
	// mask-value refuses a rule with by, and accepts one without it.
	byPlan, err := resolveShiftDate(t, salt, shiftDateRules("shop.people.born", "    days: 2\n    by: grp\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := byPlan.Column("shop", "people", cols, "born"); err == nil ||
		!strings.Contains(err.Error(), "another column") || !strings.Contains(err.Error(), "grp") {
		t.Errorf("Plan.Column with by: err = %v", err)
	}
	fn, err := plan.Column("shop", "people", cols, "born")
	if err != nil {
		t.Fatalf("Plan.Column without by: %v", err)
	}
	got, err := fn(sqlvalue.NewValue("DATE", []byte("2024-01-01"), false))
	if err != nil {
		t.Fatal(err)
	}
	want := addDaysUTC(t, "2024-01-01", shiftDateOffset(t, salt, 2, "2024-01-01"))
	if string(got.Bytes()) != want {
		t.Errorf("mask-value output %q, want %q", got.Bytes(), want)
	}
}
