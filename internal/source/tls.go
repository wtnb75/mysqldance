package source

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// SSL modes accepted by Config.SSLMode; they mirror the mysql client's
// --ssl-mode values. The empty string means SSLPreferred.
const (
	SSLDisabled       = "disabled"
	SSLPreferred      = "preferred"
	SSLRequired       = "required"
	SSLVerifyCA       = "verify-ca"
	SSLVerifyIdentity = "verify-identity"
)

// tlsVersions are the values of Config.TLSMinVersion.
var tlsVersions = map[string]uint16{
	"":    tls.VersionTLS12,
	"1.0": tls.VersionTLS10,
	"1.1": tls.VersionTLS11,
	"1.2": tls.VersionTLS12,
	"1.3": tls.VersionTLS13,
}

// legacySuites are the RSA key exchange suites that TLSLegacyCiphers adds. 3DES
// and RC4 are left out on purpose.
var legacySuites = []uint16{
	tls.TLS_RSA_WITH_AES_128_CBC_SHA,
	tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_RSA_WITH_AES_128_CBC_SHA256,
}

const tlsChangedWarning = "TLS 1.0/1.1 and RSA key exchange are deprecated and offer no forward secrecy; " +
	"the dump may contain personal data. Prefer --ssl-mode verify-ca with --ssl-ca, an SSH tunnel, or a newer server."

// tlsChanged reports whether a TLS setting differs from its default. A raised
// floor counts too: the warning is specified for any change (R-B159-1).
func (c Config) tlsChanged() bool {
	return c.TLSLegacyCiphers || tlsVersions[c.TLSMinVersion] != tls.VersionTLS12
}

// tlsOptionsGiven reports whether either TLS option was set explicitly,
// including spelling out the default version 1.2. Unlike tlsChanged, which
// decides whether a warning is due, this decides whether the handshake hint
// may still suggest both options.
func (c Config) tlsOptionsGiven() bool {
	return c.TLSMinVersion != "" || c.TLSLegacyCiphers
}

// usesTLS reports whether the connection tries TLS at all. Like the mysql
// client, it does not on a Unix socket unless asked to.
func (c Config) usesTLS() bool {
	switch c.SSLMode {
	case SSLDisabled:
		return false
	case "", SSLPreferred:
		return c.Socket == ""
	}
	return true
}

// ValidateSSL checks the TLS settings for consistency without touching the file
// system or the network, so callers can reject bad flags up front.
func (c Config) ValidateSSL() error {
	if _, ok := tlsVersions[c.TLSMinVersion]; !ok {
		return fmt.Errorf("unknown tls-min-version %q: want 1.0, 1.1, 1.2 or 1.3", c.TLSMinVersion)
	}
	switch c.SSLMode {
	case "", SSLDisabled, SSLPreferred:
		if c.SSLCA != "" {
			return fmt.Errorf("ssl-ca needs ssl-mode required, verify-ca or verify-identity, not %q", c.SSLMode)
		}
	case SSLVerifyCA:
		// Without a CA file the system roots would accept any publicly
		// issued certificate for any host, so the mysql client requires one too.
		if c.SSLCA == "" {
			return errors.New("ssl-mode verify-ca needs ssl-ca")
		}
	case SSLRequired:
	case SSLVerifyIdentity:
		// There is no host name to check on a Unix socket.
		if c.Socket != "" {
			return errors.New("ssl-mode verify-identity cannot be used with a socket; use verify-ca")
		}
	default:
		return fmt.Errorf("unknown ssl-mode %q: want disabled, preferred, required, verify-ca or verify-identity", c.SSLMode)
	}
	// An option that would have no effect is refused, not ignored.
	option := ""
	switch {
	case c.TLSMinVersion != "":
		option = "tls-min-version"
	case c.TLSLegacyCiphers:
		option = "tls-legacy-ciphers"
	}
	if option != "" && !c.usesTLS() {
		if c.SSLMode == SSLDisabled {
			return fmt.Errorf("%s cannot be used with ssl-mode disabled", option)
		}
		return fmt.Errorf("%s cannot be used with a socket in ssl-mode preferred, which does not use TLS there; "+
			"use ssl-mode required or verify-ca", option)
	}
	if c.TLSLegacyCiphers && tlsVersions[c.TLSMinVersion] == tls.VersionTLS13 {
		return errors.New("tls-legacy-ciphers has no effect with tls-min-version 1.3: its suites are for TLS 1.2 and earlier")
	}
	return nil
}

// tlsConfig builds the client TLS settings for cfg. host is the name the
// server certificate is checked against in verify-identity mode. It returns a
// nil config when the connection must stay in clear text. fallback reports
// whether the driver may fall back to clear text when the server has no TLS;
// only preferred allows it, so every stricter mode fails instead of sending
// credentials and rows unencrypted.
func tlsConfig(cfg Config, host string) (c *tls.Config, fallback bool, err error) {
	if err := cfg.ValidateSSL(); err != nil {
		return nil, false, err
	}
	mode := cfg.SSLMode
	if mode == "" {
		mode = SSLPreferred
	}
	if !cfg.usesTLS() {
		return nil, false, nil
	}

	var roots *x509.CertPool // nil means the system roots
	if cfg.SSLCA != "" {
		pem, err := os.ReadFile(cfg.SSLCA)
		if err != nil {
			return nil, false, fmt.Errorf("read ssl-ca: %w", err)
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, false, fmt.Errorf("ssl-ca %s: no certificates found", cfg.SSLCA)
		}
	}

	// InsecureSkipVerify below is deliberate: preferred and required encrypt
	// without verifying (as the mysql client does), and verify-ca replaces
	// the built-in check with verifyChain. Only verify-identity uses the
	// standard verification.
	switch {
	case mode == SSLPreferred:
		c, fallback = &tls.Config{InsecureSkipVerify: true}, true
	case mode == SSLVerifyIdentity:
		c = &tls.Config{RootCAs: roots, ServerName: host}
	case mode == SSLVerifyCA || (mode == SSLRequired && roots != nil):
		// verify-ca (or required with a CA file, by design: a CA that was
		// given must not be ignored) checks the chain but not the host
		// name. crypto/tls cannot do that natively, so skip its
		// verification and run the chain check ourselves.
		c = &tls.Config{InsecureSkipVerify: true, VerifyPeerCertificate: verifyChain(roots)}
	default: // required without a CA file: encrypt only
		c = &tls.Config{InsecureSkipVerify: true}
	}
	// The version floor and the suites are the same in every mode.
	c.MinVersion = tlsVersions[cfg.TLSMinVersion]
	if cfg.TLSLegacyCiphers {
		// Setting CipherSuites replaces Go's defaults, so list them too:
		// CipherSuites() is what Go offers by default up to TLS 1.2. The TLS
		// 1.3 suites are not configurable.
		for _, s := range tls.CipherSuites() {
			c.CipherSuites = append(c.CipherSuites, s.ID)
		}
		c.CipherSuites = append(c.CipherSuites, legacySuites...)
	}
	return c, fallback, nil
}

// innermost returns the error at the bottom of err's Unwrap chain.
func innermost(err error) error {
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	return err
}

// isTLSOfferError tells whether err is how a handshake fails when the server
// has no version or cipher suite in common with the client: MySQL 5.5.62 and
// 5.7.21 give "unexpected EOF", 5.7.44 sends a "handshake failure" alert.
func isTLSOfferError(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := innermost(err).Error()
	return msg == "tls: handshake failure" || msg == "tls: protocol version not supported" ||
		strings.HasPrefix(msg, "tls: server selected unsupported protocol version")
}

// tlsHint is added to a handshake failure. The error does not say whether the
// version or the cipher suites are the cause, so both options are named.
const tlsHint = "the server may offer only TLS 1.0/1.1 or RSA key exchange: consider --tls-min-version and " +
	"--tls-legacy-ciphers, see the risks in the README, or --ssl-mode disabled, which is plaintext"

// tlsHintConnector adds the hint to every failure to connect. Wrapping the
// connector, not the first ping, also covers a connection made later: without a
// connect timeout Open has no ping.
type tlsHintConnector struct {
	driver.Connector
	cfg Config
}

func (c tlsHintConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	return conn, withTLSHint(err, c.cfg)
}

// tlsHintError is a handshake failure with tlsHint. Its type tells
// tlsFailureFinding and hangUpFinding the hint is already there.
type tlsHintError struct{ err error }

func (e *tlsHintError) Error() string { return fmt.Sprintf("%v (%s)", e.err, tlsHint) }

func (e *tlsHintError) Unwrap() error { return e.err }

// withTLSHint adds tlsHint to err, the failure to connect with cfg, when it
// looks like a handshake that the TLS options could change and none was given.
func withTLSHint(err error, cfg Config) error {
	if err == nil || !cfg.usesTLS() || cfg.tlsOptionsGiven() || !isTLSOfferError(err) {
		return err
	}
	return &tlsHintError{err}
}

// verifyChain returns a tls.Config.VerifyPeerCertificate callback that checks
// the server's certificate chain against roots without checking its name.
func verifyChain(roots *x509.CertPool) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("server presented no certificate")
		}
		certs := make([]*x509.Certificate, len(rawCerts))
		for i, raw := range rawCerts {
			c, err := x509.ParseCertificate(raw)
			if err != nil {
				return fmt.Errorf("parse server certificate: %w", err)
			}
			certs[i] = c
		}
		inter := x509.NewCertPool()
		for _, c := range certs[1:] {
			inter.AddCert(c)
		}
		_, err := certs[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter})
		return err
	}
}
