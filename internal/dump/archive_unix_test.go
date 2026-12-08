//go:build unix

package dump

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A umask that takes the write bit of the owner must not make the temporary
// directory of an archive unusable. Not parallel: the umask is of the process.
func TestPrepareArchiveTempIgnoresUmask(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "tmp")
	old := syscall.Umask(0o277)
	defer syscall.Umask(old)
	if err := prepareArchiveTemp(slog.New(slog.DiscardHandler), tmp); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("mode = %o, want 700", fi.Mode().Perm())
	}
}

// A umask that takes the read bit of the owner must not stop the staged files
// from being read back into the tar. Not parallel: the umask is of the process.
func TestCommitTarWithUmaskWithoutOwnerRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dump.tar")
	old := syscall.Umask(0o400)
	defer syscall.Umask(old)
	st := stageArchive(t, path, 0, [][2]string{{"a.sql", "1\n"}})
	if err := st.commitTar(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	// The archive itself keeps what the umask gave it, as other output files do.
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o266 {
		t.Errorf("mode = %o, want 266", fi.Mode().Perm())
	}
}
