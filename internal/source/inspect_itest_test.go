package source

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
)

func byID(fs []finding.Finding, id string) []finding.Finding {
	var out []finding.Finding
	for _, f := range fs {
		if f.ID == id {
			out = append(out, f)
		}
	}
	return out
}

// TestInspectSendsOnlyReadOnlyStatementsAndTakesNoLock runs check against a
// database that has a MyISAM table, which makes a dump take FLUSH TABLES WITH
// READ LOCK, and looks at every statement that check sent (design document,
// section 13.6, items 1 and 3).
func TestInspectSendsOnlyReadOnlyStatementsAndTakesNoLock(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE m (a int) ENGINE=MyISAM", "CREATE TABLE i (a int) ENGINE=InnoDB", "CREATE VIEW vw AS SELECT a FROM i")

	var sent []string
	fs, err := inspect(context.Background(), cfg, []string{db, "mysql", "no_such_db_" + db[len(db)-6:]}, InspectOptions{}, func(q string) { sent = append(sent, q) })
	if err != nil {
		t.Fatal(err)
	}

	if len(sent) == 0 {
		t.Fatal("no statement was recorded")
	}
	for _, q := range sent {
		if err := checkReadOnlyStatement(q); err != nil {
			t.Errorf("sent a statement that is not allowed: %v", err)
		}
		first, _, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(q)), " ")
		if !slices.Contains([]string{"SELECT", "SHOW", "SET", "START", "ROLLBACK"}, first) || (first != "SHOW" && strings.Contains(strings.ToUpper(q), "GLOBAL")) {
			t.Errorf("sent %q", q)
		}
	}
	var transactions int
	for _, q := range sent {
		if strings.HasPrefix(strings.ToUpper(q), "START") {
			transactions++
		}
	}
	if transactions != 1 || strings.ToUpper(sent[len(sent)-1]) != "ROLLBACK" {
		t.Errorf("want one START TRANSACTION READ ONLY and a last ROLLBACK, saw %d in %q", transactions, sent)
	}

	if got := byID(fs, "C01"); len(got) == 0 || got[0].Severity == finding.Error {
		t.Errorf("C01: %+v", got)
	}
	if got := byID(fs, "C02"); len(got) != 1 {
		t.Errorf("C02: %+v", got)
	}
	c14 := byID(fs, "C14")
	if len(c14) != 3 || c14[0].Object != db || c14[0].Severity != finding.OK ||
		c14[1].Object != "mysql" || c14[1].Severity != finding.Error || !strings.Contains(c14[1].Message, "refusing to dump system database") ||
		c14[2].Severity != finding.Error || !strings.Contains(c14[2].Message, "not found") {
		t.Errorf("C14 must be ok for the good database and an error for each bad one: %+v", c14)
	}
}

// TestInspectRunsWithAReadOnlyAccount is the proof that check needs no write
// privilege (section 13.6): an account that has SELECT on the database and
// nothing else gets the same findings.
func TestInspectRunsWithAReadOnlyAccount(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE t (a int)")
	user := testUser("ro_", db)
	mustExec(t, conn,
		"CREATE USER '"+user+"'@'%' IDENTIFIED BY 'ro-pass'",
		"GRANT SELECT ON `"+db+"`.* TO '"+user+"'@'%'")
	t.Cleanup(func() { mustExec(t, conn, "DROP USER '"+user+"'@'%'") })

	cfg.User, cfg.Password = user, "ro-pass"
	fs, err := Inspect(context.Background(), cfg, []string{db})
	if err != nil {
		t.Fatal(err)
	}
	if c14 := byID(fs, "C14"); len(byID(fs, "C01")) == 0 || len(byID(fs, "C02")) != 1 || len(c14) != 1 || c14[0].Severity != finding.OK {
		t.Errorf("findings: %+v", fs)
	}
}

// TestInspectWrongPasswordIsAnErrorNotAFinding keeps "could not check" (exit 2)
// apart from "found a problem" (exit 1).
func TestInspectWrongPasswordIsAnErrorNotAFinding(t *testing.T) {
	cfg, db, _ := testDB(t)
	cfg.Password += "-wrong"
	fs, err := Inspect(context.Background(), cfg, []string{db})
	var me *mysql.MySQLError
	if err == nil || !errors.As(err, &me) || me.Number != 1045 {
		t.Fatalf("want error 1045, got %v with findings %+v", err, fs)
	}
	if len(fs) != 0 {
		t.Errorf("no findings with an error: %+v", fs)
	}
}

// TestInspectTLSFailureIsAFinding connects with verify-ca and a CA that did not
// sign the server's certificate. A server that has no TLS fails in another place
// (ErrNoTLS); both are C02 results, and neither is retried in plaintext.
func TestInspectTLSFailureIsAFinding(t *testing.T) {
	cfg, db, _ := testDB(t)
	if cfg.SSLMode == SSLDisabled {
		t.Skip("TLS is not used with this server")
	}
	cfg.SSLMode, cfg.SSLCA = SSLVerifyCA, otherCA(t)
	fs, err := Inspect(context.Background(), cfg, []string{db})
	if err != nil {
		t.Fatalf("a TLS failure is a result, not an error: %v", err)
	}
	if len(fs) != 1 || fs[0].ID != "C02" || fs[0].Severity != finding.Error || !strings.Contains(fs[0].Message, "plaintext") {
		t.Errorf("findings: %+v", fs)
	}
}

// TestInspectStartTransactionReadOnly records which servers accept the statement that
// check begins with, and that a server which does refuses a write inside it
// (design document, section 13.6, item 2). The result is written in 13.6.
func TestInspectStartTransactionReadOnly(t *testing.T) {
	_, db, conn := testDB(t)
	if isMySQL55(t, conn) {
		t.Skip("MySQL 5.5 has no START TRANSACTION READ ONLY; mysqldance check is not verified on 5.5")
	}
	mustExec(t, conn, "CREATE TABLE t (a int) ENGINE=InnoDB")
	version := serverVersion(t, conn)
	if _, err := conn.ExecContext(context.Background(), "START TRANSACTION READ ONLY"); err != nil {
		t.Fatalf("%s: START TRANSACTION READ ONLY: %v", version, err)
	}
	_, err := conn.ExecContext(context.Background(), "INSERT INTO `"+db+"`.t VALUES (1)")
	var me *mysql.MySQLError
	if !errors.As(err, &me) {
		t.Fatalf("%s: a write inside the read-only transaction must fail, got %v", version, err)
	}
	t.Logf("%s: START TRANSACTION READ ONLY accepted; INSERT inside it fails with %d: %s", version, me.Number, me.Message)
	mustExec(t, conn, "ROLLBACK")
}

// otherCA writes a CA certificate that signed nothing and returns its path.
func otherCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "unrelated test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
