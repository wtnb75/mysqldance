package scan

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// runBetterleaksFetch copies the fetch script into a temporary repository and
// runs it with a fake curl that writes content to the destination curl asks
// for. It needs no network and does not touch the real work tree. It returns
// the combined output of the script and the root of the temporary repository.
func runBetterleaksFetch(t *testing.T, content, wantSHA string) (string, string, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fetch scripts are POSIX sh")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "fetch-betterleaks-config.sh"))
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
	scriptPath := filepath.Join(scriptsDir, "fetch-betterleaks-config.sh")
	if err := os.WriteFile(scriptPath, src, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(root, "fixture.toml")
	if err := os.WriteFile(fixture, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	curl := "#!/bin/sh\nout=\"\"\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = \"-o\" ]; then out=\"$2\"; shift 2; continue; fi\n  shift\ndone\ncp '" + fixture + "' \"$out\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", scriptPath)
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"BETTERLEAKS_VERSION=v2.0.3",
		"BETTERLEAKS_SHA256="+wantSHA,
	)
	out, err := cmd.CombinedOutput()
	return string(out), root, err
}

func TestFetchBetterleaksConfigAcceptsThePinnedSHA256(t *testing.T) {
	content := "title = \"betterleaks\"\n"
	sum := sha256.Sum256([]byte(content))
	want := hex.EncodeToString(sum[:])
	out, root, err := runBetterleaksFetch(t, content, want)
	if err != nil {
		t.Fatalf("fetch failed: %v\n%s", err, out)
	}
	if out != "" {
		t.Errorf("fetch printed %q", out)
	}
	dest := filepath.Join(root, "internal", "scan", "betterleaks", "betterleaks.toml")
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("the fetched file was not written: %v", err)
	}
	if string(got) != content {
		t.Errorf("fetched file = %q, want %q", got, content)
	}
}

func TestFetchBetterleaksConfigRejectsADifferentSHA256(t *testing.T) {
	out, root, err := runBetterleaksFetch(t, "title = \"wrong\"\n", strings.Repeat("0", 64))
	if err == nil {
		t.Fatalf("fetch succeeded with a different SHA-256:\n%s", out)
	}
	for _, s := range []string{"SHA-256", "BETTERLEAKS_SHA256"} {
		if !strings.Contains(out, s) {
			t.Errorf("error %q does not contain %q", out, s)
		}
	}
	dest := filepath.Join(root, "internal", "scan", "betterleaks", "betterleaks.toml")
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("the mismatched file was kept (stat err = %v)", err)
	}
	if _, err := os.Stat(dest + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("the temporary file was kept (stat err = %v)", err)
	}
}
