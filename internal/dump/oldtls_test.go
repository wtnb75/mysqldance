package dump

import (
	"context"
	"maps"
	"os"
	"strings"
	"testing"

	"mysqldance/internal/source"
)

// TestOldServerTLS dumps an old server over TLS with --tls-min-version and
// --tls-legacy-ciphers (task test:integration:tls). It needs a server that has a
// certificate signed by the CA of MYSQLDANCE_TEST_TLS_CA.
// MYSQLDANCE_TEST_TLS_VERSION is the version the session must negotiate
// (TLSv1, TLSv1.1 or TLSv1.2), and MYSQLDANCE_TEST_TLS_MIN_VERSION the value of
// the option the server needs (empty: only the cipher suites).
func TestOldServerTLS(t *testing.T) {
	ca := os.Getenv("MYSQLDANCE_TEST_TLS_CA")
	if ca == "" {
		t.Skip("MYSQLDANCE_TEST_TLS_CA is not set")
	}
	if os.Getenv("GODEBUG") != "" {
		t.Fatal("this test shows that GODEBUG is not needed; unset it")
	}
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// The long values make the rows span many TLS records.
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, name VARCHAR(50), body LONGBLOB) ENGINE=InnoDB",
		"INSERT INTO t VALUES (1, 'a', REPEAT(X'00ff', 100000)), (2, 'é', REPEAT('x', 300000)), (3, NULL, NULL)")

	base := e.cfg
	base.TLSMinVersion, base.TLSLegacyCiphers = "", false
	dumpWith := func(t *testing.T, cfg source.Config) map[string]string {
		t.Helper()
		dir := t.TempDir()
		if err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: dir}); err != nil {
			t.Fatalf("Run(ssl-mode %s): %v", cfg.SSLMode, err)
		}
		return readFiles(t, dir)
	}
	plain := base
	plain.SSLMode = source.SSLDisabled
	want := dumpWith(t, plain)

	relaxed := base
	relaxed.TLSMinVersion = os.Getenv("MYSQLDANCE_TEST_TLS_MIN_VERSION")
	relaxed.TLSLegacyCiphers = true
	// preferred is left out: its success would not show that TLS was used.
	for _, tt := range []struct{ mode, ca string }{
		{source.SSLRequired, ""},
		{source.SSLVerifyCA, ca},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			cfg := relaxed
			cfg.SSLMode, cfg.SSLCA = tt.mode, tt.ca
			if got := dumpWith(t, cfg); !maps.Equal(got, want) {
				t.Error("the dump over TLS differs from the dump in plaintext")
			}
			findings, err := source.Inspect(context.Background(), cfg, []string{db})
			if err != nil {
				t.Fatal(err)
			}
			encrypted := "the connection is encrypted (" + os.Getenv("MYSQLDANCE_TEST_TLS_VERSION") + ")"
			found := false
			for _, f := range findings {
				found = found || f.ID == "C02" && f.Message == encrypted
			}
			if !found {
				t.Errorf("no C02 %q in %+v", encrypted, findings)
			}
		})
	}

	t.Run("verify-ca with another CA", func(t *testing.T) {
		cfg := relaxed
		cfg.SSLMode, cfg.SSLCA = source.SSLVerifyCA, os.Getenv("MYSQLDANCE_TEST_TLS_OTHER_CA")
		err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "x509") {
			t.Errorf("Run = %v, want a certificate error", err)
		}
	})

	t.Run("defaults fail with the hint", func(t *testing.T) {
		cfg := base
		cfg.SSLMode = source.SSLRequired
		err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "--tls-min-version and --tls-legacy-ciphers") {
			t.Errorf("Run = %v, want the TLS hint", err)
		}
		t.Log(err)
	})
}
