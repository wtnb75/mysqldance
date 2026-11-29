//go:build !gitleaks_default

package scan

import "testing"

// Without the gitleaks_default tag the standard rules are not in the binary,
// so useDefault = true is an error that names the key and the tag. Everything
// else reads as before.
func TestUseDefaultWithoutTheTagIsAnError(t *testing.T) {
	msg := parseErr(t, "[extend]\nuseDefault = true\n[[rules]]\nid = 'r'\nregex = 'a'\n")
	wantContains(t, msg, "useDefault", "gitleaks_default")
}

func TestUseDefaultFalseWithoutTheTagIsFine(t *testing.T) {
	c := mustParse(t, "[extend]\nuseDefault = false\n[[rules]]\nid = 'r'\nregex = 'a'\n")
	if len(c.rules) != 1 {
		t.Errorf("rules = %d, want 1", len(c.rules))
	}
}
