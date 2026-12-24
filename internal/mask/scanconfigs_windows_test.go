package mask

import (
	"os"
	"path/filepath"
	"testing"
)

// A rooted path without a drive opens on the current drive, not under the
// working directory, so its key must not be that of a file under it.
func TestScanConfigKeyOfRootedPath(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "a.toml")
	scWrite(t, config, scConfig("aa"))
	rooted := config[len(filepath.VolumeName(config)):]
	wd := filepath.Join(root, "wd")
	decoy := filepath.Join(wd, rooted)
	if err := os.MkdirAll(filepath.Dir(decoy), 0o700); err != nil {
		t.Fatal(err)
	}
	scWrite(t, decoy, scConfig("bb"))
	t.Chdir(wd)
	want, err := configKey(config)
	if err != nil {
		t.Fatal(err)
	}
	got, err := configKey(rooted)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("configKey(%q) = %q, want %q", rooted, got, want)
	}
}
