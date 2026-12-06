package source

import "testing"

// The rewrite of --latin1-as-utf8 for --target mysql is only known to read the
// column lines of SHOW CREATE TABLE right on MySQL 8.0 and 8.4 (B-127, design 14.8).
func TestLatin1RewriteSupported(t *testing.T) {
	for version, want := range map[string]bool{
		"8.0.46":                    true,
		"8.0.46-0ubuntu0.22.04.1":   true,
		"8.0.11":                    true,
		"8.4.0":                     true,
		"8.4.9-log":                 true,
		"8.1.0":                     false,
		"8.2.0":                     false,
		"8.3.0":                     false,
		"9.0.1":                     false,
		"9.4.0":                     false,
		"5.7.44-log":                false,
		"5.6.51":                    false,
		"10.11.9-MariaDB-ubu2204":   false,
		"8.0.11-TiDB-v8.5.7":        false,
		"11.4.2-MariaDB":            false,
		"5.5.5-10.6.12-MariaDB":     false,
		"":                          false,
		"garbage":                   false,
		"8":                         false,
		"8.4":                       true,
		"8.0.46-MariaDB-compatible": false,
	} {
		if got := latin1RewriteSupported(version); got != want {
			t.Errorf("latin1RewriteSupported(%q) = %v, want %v", version, got, want)
		}
	}
}
