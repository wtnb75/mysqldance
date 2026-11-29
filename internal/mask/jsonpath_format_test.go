package mask

import (
	"reflect"
	"testing"
)

func TestJSONPathBuildersAreTheInverseOfTheParser(t *testing.T) {
	keys := []string{"email", "_x1", "odd key", "a.b", "1st", "quo\"te", "back\\slash", "日本語", "<&>", ""}
	for _, key := range keys {
		p := JSONPathKey(JSONPathKey("$", "profile"), key)
		p = JSONPathWildcard(p)
		got, err := parseJSONPath(p)
		if err != nil {
			t.Fatalf("key %q: path %q does not parse: %v", key, p, err)
		}
		want := []pathStep{
			{kind: stepKey, key: "profile"},
			{kind: stepKey, key: key},
			{kind: stepWildcard},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("key %q: path %q parses to %+v, want %+v", key, p, got, want)
		}
	}
}

func TestJSONPathKeyForm(t *testing.T) {
	for _, tc := range []struct{ key, want string }{
		{"email", "$.email"},
		{"_x1", "$._x1"},
		{"odd key", `$["odd key"]`},
		{"1st", `$["1st"]`},
		{"a\"b", `$["a\"b"]`},
		{"<&>", `$["<&>"]`},
	} {
		if got := JSONPathKey("$", tc.key); got != tc.want {
			t.Errorf("JSONPathKey(%q) = %s, want %s", tc.key, got, tc.want)
		}
	}
	if got := JSONPathWildcard("$.a"); got != "$.a[*]" {
		t.Errorf("JSONPathWildcard = %s", got)
	}
}
