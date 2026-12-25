package source

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
)

func TestVersionFindings(t *testing.T) {
	cases := []struct {
		version string
		sev     finding.Severity
		want    string // a text the message of the first finding holds
		count   int
	}{
		{"8.4.13", finding.OK, "mysql8", 1},
		{"8.0.46-0ubuntu0.22.04.1", finding.OK, "mysql8", 1},
		{"9.7.4", finding.OK, "mysql8", 1}, // the one 9.x that check is tried on (B-242)
		{"9.1.0", finding.Info, "not tested", 1},
		{"9.7.5", finding.Info, "not tested", 1},
		{"8.2.0", finding.Info, "not tested", 1},
		{"5.7.44-log", finding.OK, "mysql57", 2}, // the confirmed version, with the note of the dialect
		{"5.7.30", finding.Info, "not tested", 2},
		{"5.6.51", finding.OK, "mysql57", 2},
		{"5.6.40", finding.Info, "not tested", 2},
		{"10.11.19-MariaDB-ubu2204", finding.OK, "mariadb", 2},
		{"5.5.5-11.4.2-MariaDB", finding.OK, "mariadb", 2},
		{"10.6.20-MariaDB", finding.Info, "not tested", 2},
		// TiDB reports 8.0.11, which is not the version to look at (B-149).
		{"8.0.11-TiDB-v8.5.7", finding.OK, "tidb", 2},
		{"8.0.11-TiDB-v7.5.1", finding.Info, "not tested", 2},
		{"8.0.11-tidb-v8.5.7", finding.OK, "tidb", 2}, // dialectFor does not care about the case
		{"8.0.11-TiDB-v8.5.70", finding.Info, "not tested", 2},
		// 5.5 is dumped, but check was not tried on it, so it stays "not tested".
		{"5.5.62", finding.Info, "not tested", 2},
		{"5.5.2", finding.Error, "unsupported server version", 1},
	}
	for _, c := range cases {
		fs := versionFindings(c.version)
		if len(fs) != c.count {
			t.Errorf("%s: want %d findings, got %+v", c.version, c.count, fs)
			continue
		}
		f := fs[0]
		if f.ID != "C01" || f.Scope != finding.Server || f.Object != "" {
			t.Errorf("%s: wrong id or scope: %+v", c.version, f)
		}
		if !strings.Contains(f.Message, c.want) {
			t.Errorf("%s: message %q lacks %q", c.version, f.Message, c.want)
		}
		if f.Severity != c.sev {
			t.Errorf("%s: severity %s, want %s", c.version, f.Severity, c.sev)
		}
	}
	// 5.5.62 is tested for the dump only, and 9.1.0 not at all: one message is
	// true for both.
	if got := versionFindings("5.5.62")[0].Message; !strings.Contains(got, "not tested, or is tested for the dump only") {
		t.Errorf("message %q does not leave room for a tested dump", got)
	}
	// The note of the dialect names every series that reads with it, and does not
	// promise a restore destination that was not tried for all of them.
	if got := versionFindings("5.5.62")[1].Message; !strings.Contains(got, "MySQL 5.5, 5.6 and 5.7") ||
		strings.Contains(got, "restoring into") || !strings.Contains(got, "Compatibility") {
		t.Errorf("note %q: want 5.5, 5.6 and 5.7 and a pointer to Compatibility, no restore destination", got)
	}
	// A rejected version has the message of dialectFor, as the dump has.
	_, err := dialectFor("5.5.2")
	if got := versionFindings("5.5.2")[0].Message; got != err.Error() {
		t.Errorf("message %q differs from dialectFor's %q", got, err)
	}
}

func TestSSLFindings(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		socket    bool
		version   string
		sev       finding.Severity
		recommend []string
	}{
		{"encrypted", SSLPreferred, false, "TLSv1.3", finding.OK, nil},
		{"encrypted by default", "", false, "TLSv1.2", finding.OK, nil},
		{"preferred fell back to plaintext", SSLPreferred, false, "", finding.Warn, []string{"--ssl-mode required"}},
		{"empty mode is preferred", "", false, "", finding.Warn, []string{"--ssl-mode required"}},
		{"preferred on a socket never tries", SSLPreferred, true, "", finding.Info, nil},
		{"disabled", SSLDisabled, false, "", finding.Info, nil},
		{"required but plaintext", SSLRequired, false, "", finding.Error, nil},
		{"verify-ca but plaintext", SSLVerifyCA, false, "", finding.Error, nil},
	}
	for _, c := range cases {
		f := sslFinding(c.mode, c.socket, c.version)
		if f.ID != "C02" || f.Scope != finding.Server || f.Severity != c.sev {
			t.Errorf("%s: got %+v, want C02 %s", c.name, f, c.sev)
		}
		if fmt.Sprint(f.Recommend) != fmt.Sprint(c.recommend) {
			t.Errorf("%s: recommend %v, want %v", c.name, f.Recommend, c.recommend)
		}
	}
}

func TestIsTLSError(t *testing.T) {
	tlsErrs := []error{
		errors.New("tls: protocol version not supported"),
		fmt.Errorf("wrapped: %w", tls.AlertError(70)),
		tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"},
		&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
		x509.HostnameError{Host: "h"},
		errors.New("x509: certificate signed by unknown authority"),
		fmt.Errorf("connect: %w", errors.New("tls: handshake failure")),
		mysql.ErrNoTLS,
		fmt.Errorf("connect: %w", mysql.ErrNoTLS),
	}
	for _, err := range tlsErrs {
		if !isTLSError(err) {
			t.Errorf("%v must be a TLS error", err)
		}
	}
	other := []error{
		&mysql.MySQLError{Number: 1045, Message: "Access denied for user"},
		errors.New("dial tcp 127.0.0.1:3306: connect: connection refused"),
		errors.New("read tcp 10.0.0.1:1: i/o timeout (the proxy said: tls: not today)"),
		nil,
	}
	for _, err := range other {
		if isTLSError(err) {
			t.Errorf("%v must not be a TLS error", err)
		}
	}
}

// TestTLSFailureFindingRecommendsTheTLSFlags: a handshake failure that a
// version or cipher mismatch may cause recommends the TLS flags as one line,
// and the message warns that they lower security and that disabled is plaintext.
func TestTLSFailureFindingRecommendsTheTLSFlags(t *testing.T) {
	f, ok := connectFinding(Config{}, errors.New("tls: protocol version not supported"))
	if !ok || f.ID != "C02" || f.Severity != finding.Error || f.Scope != finding.Server {
		t.Fatalf("got %+v, %v", f, ok)
	}
	if !strings.Contains(f.Message, "tls: protocol version not supported") {
		t.Errorf("message %q must carry the cause", f.Message)
	}
	for _, want := range []string{"lower security", "plaintext", "--ssl-mode disabled"} {
		if !strings.Contains(f.Message, want) {
			t.Errorf("message %q lacks %q", f.Message, want)
		}
	}
	if want := []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}; !slices.Equal(f.Recommend, want) {
		t.Errorf("recommend %v, want %v", f.Recommend, want)
	}
}

// TestTLSFailureFindingSkipsGivenTLSFlags: a flag already given is not
// recommended, and when both are given there is no TLS recommendation.
func TestTLSFailureFindingSkipsGivenTLSFlags(t *testing.T) {
	err := errors.New("tls: handshake failure")
	cases := []struct {
		name string
		cfg  Config
		want []string
	}{
		{"none", Config{}, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}},
		{"version given", Config{TLSMinVersion: "1.0"}, []string{"--tls-legacy-ciphers"}},
		{"default version given", Config{TLSMinVersion: "1.2"}, []string{"--tls-legacy-ciphers"}},
		{"ciphers given", Config{TLSLegacyCiphers: true}, []string{"--tls-min-version 1.0"}},
		{"both given", Config{TLSMinVersion: "1.0", TLSLegacyCiphers: true}, nil},
		// --tls-legacy-ciphers cannot be combined with tls-min-version 1.3 and
		// --tls-min-version is already given, so nothing is recommended.
		{"raised floor", Config{TLSMinVersion: "1.3"}, nil},
	}
	for _, c := range cases {
		f, ok := connectFinding(c.cfg, err)
		if !ok || f.ID != "C02" {
			t.Errorf("%s: got %+v, %v", c.name, f, ok)
			continue
		}
		if !slices.Equal(f.Recommend, c.want) {
			t.Errorf("%s: recommend %v, want %v", c.name, f.Recommend, c.want)
		}
	}
}

// TestTLSFailureFindingRaisedFloor: with --tls-min-version 1.3 the two TLS
// options cannot be used together and the version option is already given, so
// there is no TLS recommendation and the message does not claim that any
// option lowers security.
func TestTLSFailureFindingRaisedFloor(t *testing.T) {
	cfg := Config{TLSMinVersion: "1.3"}
	for name, err := range map[string]error{
		"handshake failure":      errors.New("tls: handshake failure"),
		"cut while being set up": fmt.Errorf("connect: %w", io.ErrUnexpectedEOF),
	} {
		f, ok := connectFinding(cfg, withTLSHint(err, cfg))
		if !ok || f.ID != "C02" || f.Severity != finding.Error || f.Scope != finding.Server {
			t.Errorf("%s: got %+v, %v; want C02 error", name, f, ok)
			continue
		}
		if f.Recommend != nil {
			t.Errorf("%s: recommend %v, want nil", name, f.Recommend)
		}
		for _, want := range []string{"minimum TLS version is 1.3", "plaintext", "--ssl-mode disabled"} {
			if !strings.Contains(f.Message, want) {
				t.Errorf("%s: message %q lacks %q", name, f.Message, want)
			}
		}
		if strings.Contains(f.Message, "lower security") {
			t.Errorf("%s: message claims lowered security: %q", name, f.Message)
		}
	}
}

// TestTLSFailureFindingCertificateStaysOnPlaintext: a certificate verification
// failure does not recommend lowering the TLS version; it keeps --ssl-mode
// disabled as before.
func TestTLSFailureFindingCertificateStaysOnPlaintext(t *testing.T) {
	for name, err := range map[string]error{
		"unknown authority":        x509.UnknownAuthorityError{},
		"certificate verification": &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
		"hostname":                 x509.HostnameError{Host: "h", Certificate: &x509.Certificate{}},
		"x509 message":             errors.New("x509: certificate has expired"),
	} {
		f, ok := connectFinding(Config{}, err)
		if !ok || f.ID != "C02" || f.Severity != finding.Error || f.Scope != finding.Server {
			t.Errorf("%s: got %+v, %v; want C02 error", name, f, ok)
			continue
		}
		if want := []string{"--ssl-mode disabled"}; !slices.Equal(f.Recommend, want) {
			t.Errorf("%s: recommend %v, want %v", name, f.Recommend, want)
		}
		if strings.Contains(f.Message, "--tls-min-version") || strings.Contains(f.Message, "--tls-legacy-ciphers") {
			t.Errorf("%s: must not suggest lowering TLS: %q", name, f.Message)
		}
	}
}

// TestTLSFailureFindingOtherTLSFailuresStayOnPlaintext: a TLS error that is
// neither a version or cipher mismatch nor a certificate failure keeps the
// plaintext recommendation.
func TestTLSFailureFindingOtherTLSFailuresStayOnPlaintext(t *testing.T) {
	for name, err := range map[string]error{
		"no TLS":        mysql.ErrNoTLS,
		"record header": tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"},
	} {
		f, ok := connectFinding(Config{}, err)
		if !ok || f.ID != "C02" || f.Severity != finding.Error {
			t.Errorf("%s: got %+v, %v; want C02 error", name, f, ok)
			continue
		}
		if want := []string{"--ssl-mode disabled"}; !slices.Equal(f.Recommend, want) {
			t.Errorf("%s: recommend %v, want %v", name, f.Recommend, want)
		}
	}
}

// TestConnectFindingUnexpectedEOF: with TLS, a connection that is cut is a C02
// result; without it, it stays a failure to connect.
func TestConnectFindingUnexpectedEOF(t *testing.T) {
	eof := fmt.Errorf("connect: %w", io.ErrUnexpectedEOF)
	cases := []struct {
		name string
		cfg  Config
		want []string
	}{
		{"default", Config{}, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}},
		{"preferred", Config{SSLMode: SSLPreferred}, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}},
		{"required", Config{SSLMode: SSLRequired}, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}},
		{"socket, asked", Config{SSLMode: SSLRequired, Socket: "/tmp/mysql.sock"}, []string{"--tls-min-version 1.0 --tls-legacy-ciphers"}},
		{"version given", Config{SSLMode: SSLRequired, TLSMinVersion: "1.0"}, []string{"--tls-legacy-ciphers"}},
		{"suites given", Config{TLSLegacyCiphers: true}, []string{"--tls-min-version 1.0"}},
		{"both are given", Config{TLSMinVersion: "1.0", TLSLegacyCiphers: true}, nil},
	}
	for _, c := range cases {
		f, ok := connectFinding(c.cfg, withTLSHint(eof, c.cfg))
		if !ok || f.ID != "C02" || f.Severity != finding.Error || f.Scope != finding.Server {
			t.Errorf("%s: got %+v, %v; want a C02 error", c.name, f, ok)
			continue
		}
		// No claim that TLS is what failed, and the risk and plaintext are named.
		for _, s := range []string{"lower security", "plaintext", "--ssl-mode disabled"} {
			if !strings.Contains(f.Message, s) {
				t.Errorf("%s: message %q lacks %q", c.name, f.Message, s)
			}
		}
		if strings.Contains(f.Message, "TLS connection failed") || !strings.Contains(f.Message, "connection was cut") ||
			!strings.Contains(f.Message, "unexpected EOF") {
			t.Errorf("%s: message %q", c.name, f.Message)
		}
		if !slices.Equal(f.Recommend, c.want) {
			t.Errorf("%s: recommend %v, want %v", c.name, f.Recommend, c.want)
		}
	}
	for name, cfg := range map[string]Config{
		"disabled":            {SSLMode: SSLDisabled},
		"preferred on socket": {Socket: "/tmp/mysql.sock"},
	} {
		if f, ok := connectFinding(cfg, withTLSHint(eof, cfg)); ok {
			t.Errorf("%s: got %+v, want a failure to connect", name, f)
		}
	}
}

func TestDatabaseNameFindings(t *testing.T) {
	// A system database and a missing one are both errors, each with the message
	// of the dump (checkNotSystem and checkDatabase).
	err := checkNotSystem("mysql")
	f, ok := databaseFinding("mysql", err)
	if !ok || f.ID != "C14" || f.Severity != finding.Error || f.Scope != finding.Database || f.Object != "mysql" || f.Message != err.Error() {
		t.Errorf("system database: %+v %v", f, ok)
	}
	if _, ok := databaseFinding("x", errors.New("connection reset")); ok {
		t.Error("a failure of the query is not a finding")
	}
	if _, ok := databaseFinding("x", nil); ok {
		t.Error("no error is no finding")
	}
}
