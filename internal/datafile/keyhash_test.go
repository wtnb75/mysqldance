package datafile

import "testing"

// KeyHash hashes the key columns alone when they are given, and the whole row
// otherwise; it is the hash whose remainder decides where files are cut.
func TestKeyHash(t *testing.T) {
	a := []string{"1", "'x'", "'a'"}
	b := []string{"1", "'y'", "'b'"}
	if KeyHash(a, []int{0}) != KeyHash(b, []int{0}) {
		t.Error("the key columns hash differs when only non-key columns changed")
	}
	if KeyHash(a, nil) == KeyHash(b, nil) {
		t.Error("the whole-row hash ignores a value")
	}
	if KeyHash(a, nil) == KeyHash([]string{"1x", "'a'"}, nil) {
		t.Error("the separator of the whole-row hash does not keep values apart")
	}
	// The separator of key columns keeps ("1", "2") apart from ("12").
	if KeyHash([]string{"1", "2"}, []int{0, 1}) == KeyHash([]string{"12", ""}, []int{0}) {
		t.Error("the separator of the key hash does not keep values apart")
	}
}
