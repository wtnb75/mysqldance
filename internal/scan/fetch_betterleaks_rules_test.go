package scan

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// runBetterleaksRulesFetch copies the fetch script into a temporary repository
// and runs it with a fake curl that writes source and a fake go that writes the
// JSON the helper would print. It needs no network and does not touch the real
// work tree. It returns the combined output of the script and the root of the
// temporary repository.
func runBetterleaksRulesFetch(t *testing.T, tarball []byte, wantSHA string, goOut string, extraEnv ...string) (string, string, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fetch scripts are POSIX sh")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "fetch-betterleaks-rules.sh"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	scriptsDir := filepath.Join(root, "scripts")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{scriptsDir, binDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scriptPath := filepath.Join(scriptsDir, "fetch-betterleaks-rules.sh")
	if err := os.WriteFile(scriptPath, src, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(root, "source.tar.gz")
	if err := os.WriteFile(fixture, tarball, 0o600); err != nil {
		t.Fatal(err)
	}
	curl := "#!/bin/sh\nout=\"\"\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = \"-o\" ]; then out=\"$2\"; shift 2; continue; fi\n  shift\ndone\ncp '" + fixture + "' \"$out\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGo := "#!/bin/sh\ncat '" + filepath.Join(binDir, "go-out.json") + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "go"), []byte(fakeGo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "go-out.json"), []byte(goOut), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", scriptPath)
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"BETTERLEAKS_VERSION=v2.0.3",
		"BETTERLEAKS_RULES_SHA256="+wantSHA,
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), root, err
}

func betterleaksSourceTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("module github.com/betterleaks/betterleaks/v2\n")
	if err := tw.WriteHeader(&tar.Header{Name: "betterleaks-2.0.3/go.mod", Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFetchBetterleaksRulesAcceptsThePinnedSHA256(t *testing.T) {
	tarball := betterleaksSourceTarball(t)
	sum := sha256.Sum256(tarball)
	want := hex.EncodeToString(sum[:])
	const jsonOut = `{"version":"v2.0.3","tests":[{"rule_id":"r","name":"n","input":"x"}]}`
	out, root, err := runBetterleaksRulesFetch(t, tarball, want, jsonOut)
	if err != nil {
		t.Fatalf("fetch failed: %v\n%s", err, out)
	}
	if out != "" {
		t.Errorf("fetch printed %q", out)
	}
	dest := filepath.Join(root, "internal", "scan", "betterleaks", "tests.json")
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("the fetched tests were not written: %v", err)
	}
	if string(got) != jsonOut {
		t.Errorf("fetched file = %q, want %q", got, jsonOut)
	}
}

func TestFetchBetterleaksRulesRejectsADifferentSHA256(t *testing.T) {
	tarball := betterleaksSourceTarball(t)
	out, root, err := runBetterleaksRulesFetch(t, tarball, strings.Repeat("0", 64), "")
	if err == nil {
		t.Fatalf("fetch succeeded with a different SHA-256:\n%s", out)
	}
	for _, s := range []string{"SHA-256", "BETTERLEAKS_RULES_SHA256"} {
		if !strings.Contains(out, s) {
			t.Errorf("error %q does not contain %q", out, s)
		}
	}
	dest := filepath.Join(root, "internal", "scan", "betterleaks", "tests.json")
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("the mismatched file was kept (stat err = %v)", err)
	}
	if _, err := os.Stat(dest + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("the temporary file was kept (stat err = %v)", err)
	}
}

func TestFetchBetterleaksRulesRejectsAVersionOtherThanThePinnedOne(t *testing.T) {
	tarball := betterleaksSourceTarball(t)
	out, _, err := runBetterleaksRulesFetch(t, tarball, "", "", "BETTERLEAKS_VERSION=v9.9.9")
	if err == nil {
		t.Fatalf("fetch succeeded with another version without its SHA-256:\n%s", out)
	}
	if !strings.Contains(out, "BETTERLEAKS_RULES_SHA256") {
		t.Errorf("error %q does not name BETTERLEAKS_RULES_SHA256", out)
	}
}
