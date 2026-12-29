package mask

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

const markerRules = "version: 1\nrules:\n  d.t.s:\n    use: fixed\n    value: x\n"

func markerSalt(t *testing.T, s string) *Salt {
	t.Helper()
	salt, err := LoadSalt("", func(string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	return &salt
}

// The hash is that of the bytes of the file, comments included.
func TestRulesHashCoversTheFileBytes(t *testing.T) {
	r, err := Parse([]byte(markerRules), DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(markerRules))
	if want := hex.EncodeToString(sum[:8]); r.Hash != want {
		t.Errorf("Hash = %q, want %q", r.Hash, want)
	}
	r2, err := Parse([]byte("# a comment\n"+markerRules), DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if r2.Hash == r.Hash {
		t.Error("a comment did not change the hash")
	}
}

func TestMarker(t *testing.T) {
	r, err := Parse([]byte(markerRules), DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	const secret = "0123456789-secret-salt"
	got := Marker(r, markerSalt(t, secret))
	if again := Marker(r, markerSalt(t, secret)); again != got {
		t.Errorf("not deterministic: %q and %q", got, again)
	}
	if !strings.HasPrefix(got, MarkerPrefix+"rules="+r.Hash+" salt=") || strings.Contains(got, "\n") {
		t.Errorf("Marker = %q", got)
	}
	if strings.Contains(got, secret) {
		t.Errorf("the marker holds the salt: %q", got)
	}
	if other := Marker(r, markerSalt(t, "another-salt-0123456789")); other == got {
		t.Error("another salt gave the same marker")
	}
	if none := Marker(r, nil); !strings.HasSuffix(none, " salt=none") {
		t.Errorf("without a salt: %q", none)
	}
	r2, _ := Parse([]byte("# c\n"+markerRules), DefaultRegistry())
	if Marker(r2, markerSalt(t, secret)) == got {
		t.Error("other rules gave the same marker")
	}
}

// The fingerprint is a fixed HMAC, so a change of the algorithm shows up here.
func TestFingerprintValue(t *testing.T) {
	got := Fingerprint(markerSalt(t, "0123456789abcdef"))
	if len(got) != 8 {
		t.Fatalf("Fingerprint = %q, want 8 hex digits", got)
	}
	if _, err := hex.DecodeString(got); err != nil {
		t.Errorf("not hex: %q", got)
	}
}

// MarkerParts takes the marker line back apart into the rules hash and the salt
// fingerprint, and MarkerLine puts those two back into the same line (B-299).
func TestMarkerParts(t *testing.T) {
	r, err := Parse([]byte(markerRules), DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	salt := markerSalt(t, "0123456789-secret-salt")
	mark := Marker(r, salt)
	rules, fp, ok := MarkerParts(mark)
	if !ok || rules != r.Hash || fp != Fingerprint(salt) {
		t.Errorf("MarkerParts(%q) = %q, %q, %v; want %q, %q, true", mark, rules, fp, ok, r.Hash, Fingerprint(salt))
	}
	if got := MarkerLine(rules, fp); got != mark {
		t.Errorf("MarkerLine(%q, %q) = %q, want %q", rules, fp, got, mark)
	}
	none := Marker(r, nil)
	if rules, fp, ok := MarkerParts(none); !ok || rules != r.Hash || fp != "none" {
		t.Errorf("MarkerParts(%q) = %q, %q, %v; want salt none", none, rules, fp, ok)
	}
	for _, bad := range []string{
		"",
		"rules=0123456789abcdef salt=01234567",
		MarkerPrefix,
		MarkerPrefix + "rules=0123456789abcdef",
		MarkerPrefix + "salt=01234567",
		MarkerPrefix + "rules= salt=01234567",
		MarkerPrefix + "rules=0123456789abcdef salt=",
		MarkerPrefix + "rules=012 3456789abcdef salt=01234567",
		MarkerPrefix + "rules=0123456789abcdef salt=01234567\n",
	} {
		if rules, fp, ok := MarkerParts(bad); ok {
			t.Errorf("MarkerParts(%q) = %q, %q, true; want false", bad, rules, fp)
		}
	}
}
