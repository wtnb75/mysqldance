package source

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"mysqldance/internal/finding"
)

// rsaKexSuites are the suites that Config.TLSLegacyCiphers adds. 3DES and RC4
// must never be among them.
var rsaKexSuites = []uint16{
	tls.TLS_RSA_WITH_AES_128_CBC_SHA,
	tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_RSA_WITH_AES_128_CBC_SHA256,
}

func TestTLSConfigMinVersionInEveryMode(t *testing.T) {
	_, _, der := testCert(t, "ca", true, nil, nil)
	ca := writeCA(t, der)
	modes := map[string]Config{
		"preferred":       {SSLMode: SSLPreferred},
		"verify-identity": {SSLMode: SSLVerifyIdentity, SSLCA: ca},
		"verify-ca":       {SSLMode: SSLVerifyCA, SSLCA: ca},
		"required+ca":     {SSLMode: SSLRequired, SSLCA: ca},
		"required":        {SSLMode: SSLRequired},
	}
	versions := map[string]uint16{
		"": tls.VersionTLS12, "1.0": tls.VersionTLS10, "1.1": tls.VersionTLS11,
		"1.2": tls.VersionTLS12, "1.3": tls.VersionTLS13,
	}
	for name, cfg := range modes {
		for v, want := range versions {
			c := cfg
			c.TLSMinVersion = v
			got, _, err := tlsConfig(c, "db.example")
			if err != nil {
				t.Fatalf("%s %q: %v", name, v, err)
			}
			if got.MinVersion != want || got.CipherSuites != nil {
				t.Errorf("%s %q: MinVersion = %x, CipherSuites = %v; want %x, nil", name, v, got.MinVersion, got.CipherSuites, want)
			}
		}
		c := cfg
		c.TLSLegacyCiphers = true
		got, _, err := tlsConfig(c, "db.example")
		if err != nil {
			t.Fatalf("%s legacy: %v", name, err)
		}
		// The version floor is a separate setting: the suites do not lower it.
		if got.MinVersion != tls.VersionTLS12 {
			t.Errorf("%s legacy: MinVersion = %x, want TLS 1.2", name, got.MinVersion)
		}
		for _, id := range rsaKexSuites {
			if !slices.Contains(got.CipherSuites, id) {
				t.Errorf("%s legacy: %s missing", name, tls.CipherSuiteName(id))
			}
		}
	}
}

// offeredSuites returns the cipher suites a client with cfg puts in its
// ClientHello.
func offeredSuites(t *testing.T, cfg *tls.Config) []uint16 {
	t.Helper()
	client, server := net.Pipe()
	seen := make(chan []uint16, 1)
	go func() {
		defer func() { _ = server.Close() }()
		_ = tls.Server(server, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			seen <- h.CipherSuites
			return nil, errors.New("seen enough")
		}}).Handshake()
	}()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_ = tls.Client(client, cfg).Handshake()
	_ = client.Close()
	select {
	case s := <-seen:
		slices.Sort(s)
		return slices.Compact(s)
	case <-time.After(5 * time.Second):
		t.Fatal("no ClientHello")
		return nil
	}
}

// TestTLSLegacyCiphersOfferDefaultPlusRSA compares what goes on the wire: the
// legacy flag adds the five RSA key exchange suites to the defaults of Go and
// removes none.
func TestTLSLegacyCiphersOfferDefaultPlusRSA(t *testing.T) {
	plain, _, err := tlsConfig(Config{SSLMode: SSLRequired}, "db.example")
	if err != nil {
		t.Fatal(err)
	}
	legacy, _, err := tlsConfig(Config{SSLMode: SSLRequired, TLSLegacyCiphers: true}, "db.example")
	if err != nil {
		t.Fatal(err)
	}
	want := append(offeredSuites(t, plain), rsaKexSuites...)
	slices.Sort(want)
	want = slices.Compact(want)
	if got := offeredSuites(t, legacy); !slices.Equal(got, want) {
		t.Errorf("offered suites = %v, want %v", got, want)
	}
}

func TestValidateSSLTLSOptions(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		want string // "" means no error
	}{
		{"unknown version", Config{TLSMinVersion: "1.4"}, "tls-min-version"},
		{"version with prefix", Config{TLSMinVersion: "TLSv1.2"}, "tls-min-version"},
		{"version with disabled", Config{SSLMode: SSLDisabled, TLSMinVersion: "1.0"}, "tls-min-version"},
		{"default version spelled out with disabled", Config{SSLMode: SSLDisabled, TLSMinVersion: "1.2"}, "tls-min-version"},
		{"ciphers with disabled", Config{SSLMode: SSLDisabled, TLSLegacyCiphers: true}, "tls-legacy-ciphers"},
		{"version with preferred on socket", Config{SSLMode: SSLPreferred, Socket: "/tmp/s.sock", TLSMinVersion: "1.0"}, "socket"},
		{"ciphers with default mode on socket", Config{Socket: "/tmp/s.sock", TLSLegacyCiphers: true}, "socket"},
		{"required on socket", Config{SSLMode: SSLRequired, Socket: "/tmp/s.sock", TLSMinVersion: "1.0", TLSLegacyCiphers: true}, ""},
		{"preferred over TCP", Config{SSLMode: SSLPreferred, TLSMinVersion: "1.0", TLSLegacyCiphers: true}, ""},
		{"disabled without the options", Config{SSLMode: SSLDisabled}, ""},
		// The added suites are for TLS 1.2 and earlier, so they would do nothing.
		{"ciphers with 1.3 only", Config{TLSMinVersion: "1.3", TLSLegacyCiphers: true}, "tls-legacy-ciphers"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.ValidateSSL()
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("ValidateSSL = %v, want nil", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("ValidateSSL = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestDriverConfigWarnsOnceForChangedTLS(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		want int
	}{
		{"defaults", Config{}, 0},
		{"default version spelled out", Config{TLSMinVersion: "1.2"}, 0},
		{"lower version", Config{TLSMinVersion: "1.0"}, 1},
		{"higher version", Config{TLSMinVersion: "1.3"}, 1},
		{"legacy ciphers", Config{TLSLegacyCiphers: true}, 1},
		{"both", Config{TLSMinVersion: "1.1", TLSLegacyCiphers: true}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			c := tt.cfg
			c.Log = jsonLogger(&buf, slog.LevelDebug)
			if _, _, err := driverConfig(c); err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(buf.String(), "no forward secrecy"); got != tt.want {
				t.Errorf("warnings = %d, want %d; log: %s", got, tt.want, buf.String())
			}
			if tt.want > 0 && !strings.Contains(buf.String(), `"level":"WARN"`) {
				t.Errorf("not a warning: %s", buf.String())
			}
		})
	}
}

// rsaTestCert is a self-signed RSA certificate: RSA key exchange needs one.
func rsaTestCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// tlsServer is a fake MySQL server that advertises CLIENT_SSL. It reads the
// SSLRequest packet and the first bytes of the TLS handshake as srv says: with a
// nil srv it answers the ClientHello with part of a record and hangs up, which
// gives the "unexpected EOF" seen against MySQL 5.5.62 and 5.7.21. A
// finished handshake sends the negotiated state to done, and the server hangs
// up.
func tlsServer(t *testing.T, srv *tls.Config) (Config, <-chan tls.ConnectionState) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	done := make(chan tls.ConnectionState, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				greeting := plainHandshake()
				// The low capability flags follow the 4-byte header, the version
				// and its NUL, the connection id, the auth data and the filler.
				low := 4 + 1 + len("8.0.0-fake\x00") + 4 + 8 + 1
				greeting[low+1] |= 0x08 // CLIENT_SSL (0x0800)
				if _, err := c.Write(greeting); err != nil {
					return
				}
				if _, err := io.ReadFull(c, make([]byte, 4+32)); err != nil {
					return
				}
				if srv == nil {
					// Read the whole ClientHello first, so the close is not a reset.
					hdr := make([]byte, 5)
					if _, err := io.ReadFull(c, hdr); err != nil {
						return
					}
					_, _ = io.ReadFull(c, make([]byte, int(hdr[3])<<8|int(hdr[4])))
					_, _ = c.Write([]byte{0x15}) // the first byte of an alert record
					return
				}
				tc := tls.Server(c, srv)
				if tc.Handshake() == nil {
					done <- tc.ConnectionState()
				}
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return Config{Host: "127.0.0.1", Port: addr.Port, User: "u", SSLMode: SSLRequired, ConnectTimeout: 5 * time.Second}, done
}

const hintFlags = "--tls-min-version and --tls-legacy-ciphers"

// TestTLSHintOnHandshakeFailure covers the three ways an old server fails the
// default handshake. The message does not tell which setting is missing, so the
// hint names both and the plaintext mode.
func TestTLSHintOnHandshakeFailure(t *testing.T) {
	cert := rsaTestCert(t)
	for name, srv := range map[string]*tls.Config{
		"hang up on ClientHello": nil,
		"old version only":       {Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11},
		"RSA key exchange only":  {Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_GCM_SHA256}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _ := tlsServer(t, srv)
			_, err := Open(context.Background(), cfg, "app")
			if err == nil || !strings.Contains(err.Error(), hintFlags) || !strings.Contains(err.Error(), "--ssl-mode disabled") {
				t.Errorf("Open error = %v, want the TLS hint", err)
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("Open error spans lines: %q", err)
			}

			// Without a connect timeout there is no first ping, and the
			// connection is made later.
			unlimited := cfg
			unlimited.ConnectTimeout = 0
			if _, err := Open(context.Background(), unlimited, "app"); err == nil || !strings.Contains(err.Error(), hintFlags) {
				t.Errorf("Open error without a connect timeout = %v, want the TLS hint", err)
			}

			changed := cfg
			changed.TLSMinVersion = "1.3"
			if _, err := Open(context.Background(), changed, "app"); err == nil || strings.Contains(err.Error(), hintFlags) {
				t.Errorf("Open error with an option given = %v, want no hint", err)
			}

			// Spelling out the default version still counts as given.
			spelled := cfg
			spelled.TLSMinVersion = "1.2"
			if _, err := Open(context.Background(), spelled, "app"); err == nil || strings.Contains(err.Error(), hintFlags) {
				t.Errorf("Open error with the default version spelled out = %v, want no hint", err)
			}
		})
	}
}

// TestTLSHintOnlyWhenNoOptionsGiven: the hint is added only when neither TLS
// option is given, and spelling out the default version 1.2 counts as given.
func TestTLSHintOnlyWhenNoOptionsGiven(t *testing.T) {
	eof := io.ErrUnexpectedEOF
	for name, c := range map[string]struct {
		cfg  Config
		want bool
	}{
		"none":                        {Config{}, true},
		"default version spelled out": {Config{TLSMinVersion: "1.2"}, false},
		"lower version":               {Config{TLSMinVersion: "1.0"}, false},
		"raised version":              {Config{TLSMinVersion: "1.3"}, false},
		"legacy ciphers":              {Config{TLSLegacyCiphers: true}, false},
		"both":                        {Config{TLSMinVersion: "1.1", TLSLegacyCiphers: true}, false},
		"disabled":                    {Config{SSLMode: SSLDisabled}, false},
		"preferred on socket":         {Config{Socket: "/tmp/mysql.sock"}, false},
	} {
		_, got := withTLSHint(eof, c.cfg).(*tlsHintError)
		if got != c.want {
			t.Errorf("%s: hint = %v, want %v", name, got, c.want)
		}
	}
}

// TestNoTLSHintBeforeHandshake: a server that hangs up before its greeting is
// not a TLS problem.
func TestNoTLSHintBeforeHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	cfg := Config{Host: "127.0.0.1", Port: addr.Port, User: "u", SSLMode: SSLRequired, ConnectTimeout: 5 * time.Second}
	if _, err := Open(context.Background(), cfg, "app"); err == nil || strings.Contains(err.Error(), hintFlags) {
		t.Errorf("Open error = %v, want no TLS hint", err)
	}
}

// TestTLSOptionsCompleteHandshake: the two options are what an old server needs,
// each on its own account.
func TestTLSOptionsCompleteHandshake(t *testing.T) {
	cert := rsaTestCert(t)
	old := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11,
		CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_256_CBC_SHA}}
	cfg, done := tlsServer(t, old)
	cfg.TLSMinVersion, cfg.TLSLegacyCiphers = "1.0", true
	if _, err := Open(context.Background(), cfg, "app"); err == nil {
		t.Fatal("Open succeeded against a server that hangs up after the handshake")
	}
	select {
	case st := <-done:
		if st.Version != tls.VersionTLS11 || st.CipherSuite != tls.TLS_RSA_WITH_AES_256_CBC_SHA {
			t.Errorf("negotiated %x %s", st.Version, tls.CipherSuiteName(st.CipherSuite))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handshake did not finish")
	}
}

// TestInspectHangUpIsC02: a server that hangs up during the handshake, as MySQL
// 5.5.62 does, is a C02 result, with the options given or not.
func TestInspectHangUpIsC02(t *testing.T) {
	cfg, _ := tlsServer(t, nil)
	changed := cfg
	changed.TLSMinVersion = "1.0"
	spelled := cfg
	spelled.TLSMinVersion = "1.2"
	for name, c := range map[string]struct {
		cfg  Config
		want []string
		hint bool
	}{
		"defaults":        {cfg, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}, true},
		"option given":    {changed, []string{"--tls-legacy-ciphers"}, false},
		"default spelled": {spelled, []string{"--tls-legacy-ciphers"}, false},
	} {
		fs, err := Inspect(context.Background(), c.cfg, []string{"app"})
		if err != nil || len(fs) != 1 || fs[0].ID != "C02" || fs[0].Severity != finding.Error {
			t.Errorf("%s: Inspect = %+v, %v; want one C02 error", name, fs, err)
			continue
		}
		if got := strings.Contains(fs[0].Message, hintFlags); got != c.hint {
			t.Errorf("%s: message has the hint = %v, want %v: %s", name, got, c.hint, fs[0].Message)
		}
		if n := strings.Count(fs[0].Message, "--tls-min-version"); n > 1 {
			t.Errorf("%s: the hint appears %d times: %s", name, n, fs[0].Message)
		}
		if !slices.Equal(fs[0].Recommend, c.want) {
			t.Errorf("%s: recommend %v, want %v", name, fs[0].Recommend, c.want)
		}
	}
}

func TestInspectTLSHint(t *testing.T) {
	cfg, _ := tlsServer(t, &tls.Config{Certificates: []tls.Certificate{rsaTestCert(t)}, MaxVersion: tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_GCM_SHA256}})
	fs, err := Inspect(context.Background(), cfg, []string{"app"})
	if err != nil || len(fs) != 1 || fs[0].ID != "C02" || !strings.Contains(fs[0].Message, hintFlags) {
		t.Errorf("Inspect = %+v, %v; want one C02 finding with the TLS hint", fs, err)
	}
	// The hint already says what disabled does; do not say it twice.
	if len(fs) == 1 && strings.Count(fs[0].Message, "--ssl-mode disabled") != 1 {
		t.Errorf("message repeats itself: %s", fs[0].Message)
	}
	if len(fs) == 1 && !slices.Equal(fs[0].Recommend, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}) {
		t.Errorf("recommend %v", fs[0].Recommend)
	}
}
