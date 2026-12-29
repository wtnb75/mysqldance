package mask

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// MarkerPrefix starts the comment line that every output file of a masked run
// carries (B-175). A reader of a file looks for a line that starts with it.
const MarkerPrefix = "-- mysqldance: masked "

// fingerprintLabel is what the salt is applied to for the fingerprint. It is
// fixed and differs from every label the transforms derive their keys with.
const fingerprintLabel = "mysqldance/mask/fingerprint"

// Fingerprint returns the first 4 bytes of HMAC-SHA256(salt, fingerprintLabel)
// as 8 hex digits, or "none" when no salt was given. The salt cannot be got back
// from it: the output is a hash, and a salt is at least MinSaltLen bytes.
func Fingerprint(salt *Salt) string {
	if salt == nil {
		return "none"
	}
	m := hmac.New(sha256.New, salt.Bytes())
	m.Write([]byte(fingerprintLabel))
	return hex.EncodeToString(m.Sum(nil)[:4])
}

// Marker returns the comment line, without its newline, that says an output file
// was masked with rules (their hash) and a salt (its fingerprint). It holds no
// time and no random value, so equal inputs give equal bytes.
func Marker(rules *Rules, salt *Salt) string {
	return MarkerLine(rules.Hash, Fingerprint(salt))
}

// MarkerLine returns the marker line for a rules hash and a salt fingerprint,
// as Marker writes them.
func MarkerLine(rulesHash, saltFingerprint string) string {
	return MarkerPrefix + "rules=" + rulesHash + " salt=" + saltFingerprint
}

// MarkerParts takes a marker line apart into the rules hash and the salt
// fingerprint that MarkerLine wrote. ok is false when mark is not a marker
// line of that form (B-299).
func MarkerParts(mark string) (rulesHash, saltFingerprint string, ok bool) {
	rest, ok := strings.CutPrefix(mark, MarkerPrefix)
	if !ok {
		return "", "", false
	}
	rest, ok = strings.CutPrefix(rest, "rules=")
	if !ok {
		return "", "", false
	}
	rulesHash, saltFingerprint, ok = strings.Cut(rest, " salt=")
	if !ok || rulesHash == "" || saltFingerprint == "" ||
		strings.ContainsAny(rulesHash+saltFingerprint, " \t\r\n") {
		return "", "", false
	}
	return rulesHash, saltFingerprint, true
}
