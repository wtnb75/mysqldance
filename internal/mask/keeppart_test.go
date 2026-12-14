package mask

import (
	"strings"
	"testing"
	"unicode/utf8"

	"mysqldance/internal/sqlvalue"
)

func keepPartRules(column, extra string) string {
	return "version: 1\nrules:\n  shop.users." + column + ":\n    use: hash_keep_part\n" + extra
}

// keepPartRunner returns a function that masks one value of the column v.
func keepPartRunner(t *testing.T, salt, extra string) func(string) (string, error) {
	t.Helper()
	plan, err := resolveRules(t, shapeCatalog(), keepPartRules("v", extra), shapeSaltOf(t, salt))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var cols []sqlvalue.Column
	idx := -1
	for i, c := range shapeCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName})
		if c.Name == "v" {
			idx = i
		}
	}
	fn, err := plan.Table("shop", "users", cols)
	if err != nil {
		t.Fatal(err)
	}
	return func(s string) (string, error) {
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
		}
		row[idx] = sqlvalue.NewValue("VARCHAR", []byte(s), false)
		if err := fn(row); err != nil {
			return "", err
		}
		return string(row[idx].Bytes()), nil
	}
}

func TestHashKeepPartIsRegistered(t *testing.T) {
	tr, ok := DefaultRegistry().Lookup("hash_keep_part")
	if !ok {
		t.Fatal("hash_keep_part is not registered")
	}
	if tr.Version != 1 || !tr.NeedsSalt || !tr.BreaksKeys || !tr.UniqueChecked || tr.NoDomain || tr.BuildLeaf == nil {
		t.Errorf("transform = %+v", tr)
	}
}

func TestHashKeepPartColumnsAndErrorsBeforeTheDump(t *testing.T) {
	salt := shapeSaltOf(t, shapeSalt)
	for _, c := range []string{"v", "u3", "l1", "t", "code", "id"} {
		if _, err := resolveRules(t, shapeCatalog(), keepPartRules(c, "    keep_last: 4\n"), salt); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
	for _, c := range []string{"n", "b"} {
		_, err := resolveRules(t, shapeCatalog(), keepPartRules(c, "    keep_last: 4\n"), salt)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "does not apply") {
			t.Errorf("%s: err = %v", c, err)
		}
	}
	for _, extra := range []string{
		"",                                       // nothing to keep
		"    keep_first: 0\n    keep_last: 0\n",  // all zero
		"    keep_domain: false\n",               // all false
		"    keep_last: -1\n",                    // negative
		"    keep_first: -3\n    keep_last: 2\n", // negative
	} {
		_, err := resolveRules(t, shapeCatalog(), keepPartRules("v", extra), salt)
		if err == nil {
			t.Errorf("%q: no error", extra)
		}
	}
	// A value of the wrong kind or an unknown argument is an error of Parse.
	for _, extra := range []string{"    keep_last: \"4\"\n", "    keep_domain: 1\n    keep_last: 4\n", "    keep_last: 4\n    unknown_arg: true\n"} {
		if _, err := Parse([]byte(keepPartRules("v", extra)), DefaultRegistry()); err == nil {
			t.Errorf("%q: no error", extra)
		}
	}
	// A missing salt is an error too.
	if _, err := resolveRules(t, shapeCatalog(), keepPartRules("v", "    keep_last: 4\n"), nil); err == nil || !strings.Contains(err.Error(), "needs a salt") {
		t.Errorf("no salt: err = %v", err)
	}
	// A domain is allowed (as for hash_keep_shape); an argument value is not echoed.
	if _, err := resolveRules(t, shapeCatalog(), keepPartRules("v", "    keep_last: 4\n    domain: d\n"), salt); err != nil {
		t.Errorf("domain: %v", err)
	}
}

func TestHashKeepPartKeepLast(t *testing.T) {
	run := keepPartRunner(t, shapeSalt, "    keep_last: 4\n")
	in := "4111-1111-1111-5678"
	out, err := run(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "5678") || len(out) != len(in) || out == in {
		t.Errorf("out = %q", out)
	}
	for i := range in {
		if (in[i] >= '0' && in[i] <= '9') != (out[i] >= '0' && out[i] <= '9') || (in[i] == '-') != (out[i] == '-') {
			t.Errorf("class differs at %d: %q -> %q", i, in, out)
		}
	}
	// The other part of the value changes the output (the whole value is hashed).
	other, _ := run("4111-1111-2222-5678")
	if other == out || !strings.HasSuffix(other, "5678") {
		t.Errorf("other = %q, out = %q", other, out)
	}
	if again, _ := run(in); again != out {
		t.Errorf("not deterministic: %q %q", out, again)
	}
}

func TestHashKeepPartKeepFirstAndLastCountCharacters(t *testing.T) {
	run := keepPartRunner(t, shapeSalt, "    keep_first: 2\n    keep_last: 1\n")
	in := "山田太郎abc花"
	out, err := run(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "山田") || !strings.HasSuffix(out, "花") {
		t.Errorf("out = %q", out)
	}
	if len(out) != len(in) || utf8.RuneCountInString(out) != utf8.RuneCountInString(in) {
		t.Errorf("length differs: %q -> %q", in, out)
	}
	if mid := out[len("山田") : len(out)-len("花")]; mid == "太郎abc" {
		t.Errorf("the middle was kept: %q", out)
	}
}

func TestHashKeepPartKeepDomain(t *testing.T) {
	run := keepPartRunner(t, shapeSalt, "    keep_domain: true\n")
	in := "Alice.Smith+tag@corp.example.org"
	out, err := run(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "@corp.example.org") || len(out) != len(in) || strings.HasPrefix(out, "Alice") {
		t.Errorf("out = %q", out)
	}
	// The last @ splits, and a second @ before it is punctuation in the local part.
	out, err = run("a@b@corp.example.org")
	if err != nil || !strings.HasSuffix(out, "@corp.example.org") || len(out) != len("a@b@corp.example.org") {
		t.Errorf("out = %q, err = %v", out, err)
	}
	// Combined with keep_first.
	both := keepPartRunner(t, shapeSalt, "    keep_first: 2\n    keep_domain: true\n")
	out, err = both(in)
	if err != nil || !strings.HasPrefix(out, "Al") || !strings.HasSuffix(out, "@corp.example.org") || out == in {
		t.Errorf("out = %q, err = %v", out, err)
	}
}

func TestHashKeepPartNoAtIsAnErrorWithoutTheValue(t *testing.T) {
	run := keepPartRunner(t, shapeSalt, "    keep_domain: true\n")
	_, err := run("secret-no-at-sign")
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "users") && !strings.Contains(err.Error(), `"v"`) {
		t.Errorf("err = %v", err)
	}
}

func TestHashKeepPartShortValueIsReplacedWhole(t *testing.T) {
	for _, tc := range []struct{ extra, in string }{
		{"    keep_last: 4\n", "1234"},
		{"    keep_last: 4\n", "123"},
		{"    keep_first: 2\n    keep_last: 2\n", "12345"[:4]},
		{"    keep_first: 3\n    keep_last: 3\n", "123456"},
		{"    keep_first: 50\n", "1234567890"},
		{"    keep_first: 3\n    keep_domain: true\n", "ab@c"}, // the kept parts cover it
		{"    keep_first: 3\n    keep_domain: true\n", "9@9"},
	} {
		run := keepPartRunner(t, shapeSalt, tc.extra)
		changed := false
		for _, v := range []string{tc.in, "9" + tc.in[1:], "8" + tc.in[1:], "7" + tc.in[1:]} {
			out, err := run(v)
			if err != nil {
				t.Fatalf("%q %q: %v", tc.extra, v, err)
			}
			if len(out) != len(v) {
				t.Errorf("%q: length differs: %q", v, out)
			}
			if out != v {
				changed = true
			}
		}
		if !changed {
			t.Errorf("%q with %q: the value passed through", tc.in, tc.extra)
		}
	}
}

func TestHashKeepPartKeepsNullAndEmptyAndRejectsBadInput(t *testing.T) {
	run := keepPartRunner(t, shapeSalt, "    keep_last: 2\n")
	if out, err := run(""); err != nil || out != "" {
		t.Errorf("empty: %q, %v", out, err)
	}
	if _, err := run("ab\xffcd"); err == nil || strings.Contains(err.Error(), "ab") {
		t.Errorf("invalid UTF-8: err = %v", err)
	}
	fn, err := buildHashKeepPart(BuildContext{Key: []byte("k"), Args: map[string]any{"keep_last": int64(2)}, Column: Column{Name: "v", CharacterSet: "utf8mb4"}})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := fn(Input{Value: sqlvalue.NewValue("VARCHAR", nil, true)}); err != nil || !out.IsNull() {
		t.Errorf("NULL: %v, %v", out, err)
	}
}

func TestHashKeepPartCharset(t *testing.T) {
	fn, err := buildHashKeepPart(BuildContext{Key: []byte("k"), Args: map[string]any{"keep_last": int64(1)}, Column: Column{Name: "v", CharacterSet: "latin1"}})
	if err != nil {
		t.Fatal(err)
	}
	// A wide character in the kept part needs no replacement character.
	if _, err := fn(Input{Value: sqlvalue.NewValue("VARCHAR", []byte("abcé"), false)}); err != nil {
		t.Errorf("kept é: %v", err)
	}
	// One in the replaced part does.
	if _, err := fn(Input{Value: sqlvalue.NewValue("VARCHAR", []byte("éabc"), false)}); err == nil {
		t.Error("replaced é in latin1 was accepted")
	}
}

func TestHashKeepPartUnderAPath(t *testing.T) {
	leaf, err := buildKeepPartLeaf(BuildContext{Key: []byte("k"), Args: map[string]any{"keep_last": int64(4)}, Column: Column{Name: "j", CharacterSet: "utf8mb4"}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := leaf(Leaf{Kind: LeafString, Text: []byte("1234-5678-9012")})
	if err != nil || !strings.HasSuffix(string(out.Text), "9012") || len(out.Text) != 14 {
		t.Errorf("out = %q, err = %v", out.Text, err)
	}
	if _, err := leaf(Leaf{Kind: LeafNumber, Text: []byte("5")}); err == nil {
		t.Error("a number was accepted")
	}
}
