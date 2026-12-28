package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeScanDump writes a dump of one database, "shop", with a table users whose
// column mail holds an address and whose column memo holds one too, and returns
// the directory. The data file is as mysqldance writes it.
func writeScanDump(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	const head = "\\C utf8mb4\nSET NAMES utf8mb4;\nSET TIME_ZONE='+00:00';\nSET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\n" +
		"SET FOREIGN_KEY_CHECKS=0;\nSET UNIQUE_CHECKS=0;\n"
	schema := head + "\nCREATE DATABASE IF NOT EXISTS `shop` /*!40100 DEFAULT CHARACTER SET utf8mb4 */;\nUSE `shop`;\n" +
		"\nDROP TABLE IF EXISTS `users`;\nCREATE TABLE `users` (\n  `id` int NOT NULL,\n  `mail` varchar(100) DEFAULT NULL,\n" +
		"  `memo` text,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;\n"
	data := head + "USE `shop`;\nINSERT INTO `users` VALUES\n(1,'a@example.com','call a@example.com'),\n(2,NULL,'none');\n"
	for name, text := range map[string]string{"shop.00-schema.sql": schema, "shop.10-data.users.sql": data} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestScanDumpDirReportsLikeADatabase(t *testing.T) {
	dir := writeScanDump(t)
	var out, errOut bytes.Buffer
	if code := runScan([]string{"--dump-dir", dir, "--format", "json"}, noEnv, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := `{"database":"shop","table":"users","column":"mail","path":"","rule":"pii-email","rows":1,"scanned":1}` + "\n" +
		`{"database":"shop","table":"users","column":"memo","path":"","rule":"pii-email","rows":1,"scanned":2}` + "\n"
	if out.String() != want {
		t.Errorf("report:\n%s\nwant:\n%s", out.String(), want)
	}
	// A named database picks from the dump; one that is not in it is an error.
	out.Reset()
	if code := runScan([]string{"--dump-dir", dir, "shop"}, noEnv, &out, &errOut); code != 0 {
		t.Errorf("named database: exit %d", code)
	}
	if code := runScan([]string{"--dump-dir", dir, "other"}, noEnv, io.Discard, io.Discard); code != scanCannotRun {
		t.Errorf("a database that is not in the dump: exit %d, want %d", code, scanCannotRun)
	}
}

// A value found in the files fails --check, also in a column that a rule covers.
func TestScanDumpDirCheckFailsOnAValueLeft(t *testing.T) {
	dir := writeScanDump(t)
	rules := writeFile(t, "rules.yml", "version: 1\nrules:\n  shop.users.mail:\n    use: nullify\n", 0o600)
	var out, errOut bytes.Buffer
	code := runScan([]string{"--dump-dir", dir, "--mask-rules", rules, "--check"}, noEnv, &out, &errOut)
	if code != scanUnmasked {
		t.Fatalf("exit %d, want %d\nstderr: %s", code, scanUnmasked, errOut.String())
	}
	if !strings.Contains(out.String(), "memo") || strings.Contains(out.String(), "a@example.com") {
		t.Errorf("report: %s", out.String())
	}
	covered := writeFile(t, "rules.yml", "version: 1\nrules:\n  shop.users.mail:\n    use: nullify\n  shop.users.memo:\n    use: nullify\n", 0o600)
	if code := runScan([]string{"--dump-dir", dir, "--mask-rules", covered, "--check"}, noEnv, io.Discard, io.Discard); code != scanUnmasked {
		t.Errorf("covered but still in the files: exit %d, want %d", code, scanUnmasked)
	}
}

func TestScanDumpDirExcludesTheFlagsOfADatabase(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"--host", "db"}, {"-h", "db"}, {"-P", "3307"}, {"-u", "me"}, {"--socket", "/x"}, {"--password-file", "/x"},
		{"--defaults-file", "/x"}, {"--ssl-mode", "disabled"}, {"--ssl-ca", "/x"}, {"--tls-min-version", "1.2"},
		{"--tls-legacy-ciphers"}, {"--exclude-table", "shop.users"}, {"--no-lock"}, {"--sample-percent", "10"},
	} {
		var errOut bytes.Buffer
		all := append([]string{"--dump-dir", dir}, args...)
		if _, err := parseScan(all, noEnv, &errOut); err == nil {
			t.Errorf("%v: accepted together with --dump-dir", args)
		} else if !strings.Contains(errOut.String(), "--dump-dir") {
			t.Errorf("%v: the message does not name --dump-dir: %s", args, errOut.String())
		}
	}
	if _, err := parseScan([]string{"--dump-dir", "", "shop"}, noEnv, io.Discard); err == nil {
		t.Error("an empty --dump-dir was accepted")
	}
	if _, err := parseScan([]string{"--dump-dir", dir, "--log-level", "debug"}, noEnv, io.Discard); err != nil {
		t.Errorf("--log-level with --dump-dir: %v", err)
	}
}

func TestScanDumpDirFailsWithoutAValueInTheError(t *testing.T) {
	dir := writeScanDump(t)
	data := filepath.Join(dir, "shop.10-data.users.sql")
	text, err := os.ReadFile(data)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(text), "'none')", "'hunter2-secret',1)", 1)
	if err := os.WriteFile(data, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := runScan([]string{"--dump-dir", dir}, noEnv, &out, &errOut); code != scanCannotRun {
		t.Fatalf("exit %d, want %d", code, scanCannotRun)
	}
	if strings.Contains(errOut.String(), "hunter2-secret") || out.Len() != 0 {
		t.Errorf("stderr %q, stdout %q", errOut.String(), out.String())
	}
}

// scan reads SQL dumps: a JSON Lines dump is an error, not an empty report.
func TestScanDumpDirRefusesJSONL(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"shop.00-schema.json":      `{"database":"shop","tables":[]}`,
		"shop.10-data.users.jsonl": "{\"id\":1}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	if code := runScan([]string{"--dump-dir", dir}, noEnv, &out, &errOut); code != scanCannotRun {
		t.Errorf("exit %d, want %d", code, scanCannotRun)
	}
	for _, want := range []string{"JSON Lines", "--format jsonl"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("stderr %q does not contain %q", errOut.String(), want)
		}
	}
	if out.Len() != 0 {
		t.Errorf("stdout %q, want nothing", out.String())
	}
}
