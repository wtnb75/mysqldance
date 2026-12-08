package dump

// --archive tar (B-161, design 19): the output is one tar file. The files are
// staged in a temporary directory of this archive, put into a temporary tar in
// the order of their names, and that tar replaces the archive by one rename.

import (
	"archive/tar"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// tarModTime is the modification time of every entry. Like the other header
// fields it is part of the output (design 19.3), so it is fixed.
var tarModTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// tarDefaultMode is the mode of the entries without Options.FileMode.
const tarDefaultMode = 0o644

// lockSuffix names the lock file of an archive: <archive>.lock.
const lockSuffix = ".lock"

// maxNameBytes is the longest file name of the usual file systems.
const maxNameBytes = 255

// errArchiveBusy means another run holds the lock of the archive.
var errArchiveBusy = errors.New("archive is in use by another mysqldance run; wait for it to finish")

// CheckOutput reports whether path can be the output of a run: the archive file
// of --archive tar, or else the output directory. It only looks at the path, so
// it can run before anything is read. A path that does not exist is accepted.
func CheckOutput(path string, archive bool) error {
	if !archive {
		// Every other problem of the path is reported when it is made or used.
		// Cleaned, as prepareOutDir does: "file/" is a file that is in the way.
		if fi, err := os.Stat(filepath.Clean(path)); err == nil && !fi.IsDir() {
			return fmt.Errorf("output path %s is not a directory", path)
		}
		return nil
	}
	base := filepath.Base(path)
	if path == "" || os.IsPathSeparator(path[len(path)-1]) || base == "." || base == ".." {
		return fmt.Errorf("archive path %q names a directory, not a file", path)
	}
	if len(base) > maxNameBytes-len(lockSuffix) {
		return fmt.Errorf("the file name of archive path %s is too long: with %s of its lock file it passes %d bytes", path, lockSuffix, maxNameBytes)
	}
	// A dump into the same directory sweeps the files with such names.
	if isTempName(base) {
		return fmt.Errorf("archive path %s has the name of a temporary file of mysqldance", path)
	}
	// The lock of the archive x is x.lock, which an archive of that name would
	// replace while a run holds it.
	if strings.HasSuffix(strings.ToLower(path), lockSuffix) {
		return fmt.Errorf("archive path %s must not end with %s, the name of a lock file", path, lockSuffix)
	}
	// Lstat: the rename would replace a symlink itself, not what it points to.
	// Cleaned, as Run uses the path.
	fi, err := os.Lstat(filepath.Clean(path))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		return fmt.Errorf("refusing to replace %s: not a regular file", path)
	}
	return nil
}

// lockArchive takes the exclusive lock of the archive at path (see lockFileAt).
func lockArchive(path string) (unlock func() error, err error) {
	return lockFileAt(path+lockSuffix, path, errArchiveBusy)
}

// archiveTempDir is the directory of the temporary files of the archive at path.
// It is next to the archive, so the rename never crosses a file system, and it is
// one per archive, so a run never sweeps the files of another. The name holds a
// hash because the archive's own name can be as long as a name can be. It is not
// a temporary name (see isTempName), so a dump into the same directory leaves it.
// The name is hashed as spelled: folding the case would make two archives of a
// case-sensitive file system share it (R-B161-1).
func archiveTempDir(path string) string {
	sum := sha256.Sum256([]byte(filepath.Base(path)))
	return filepath.Join(filepath.Dir(path), fmt.Sprintf(".mysqldance-archive-%x", sum[:8]))
}

// prepareArchiveTemp makes the temporary directory of an archive, readable by
// the owner only. One that is there already, left by a killed run or put there
// by someone else, is not used as it is: its temporary files are removed, then
// the directory itself, and it is made again. Anything else in it, or a
// directory this user may not remove, is an error. The caller holds the lock of
// the archive.
func prepareArchiveTemp(log *slog.Logger, dir string) error {
	err := os.Mkdir(dir, 0o700)
	if errors.Is(err, fs.ErrExist) {
		fi, serr := os.Lstat(dir)
		if serr != nil {
			return serr
		}
		if !fi.IsDir() {
			return fmt.Errorf("temporary directory %s is not a directory", dir)
		}
		if err := sweepTemps(log, dir); err != nil {
			return err
		}
		if err := os.Remove(dir); err != nil {
			return fmt.Errorf("remove the temporary directory an earlier run left: %w", err)
		}
		err = os.Mkdir(dir, 0o700)
	}
	if err != nil {
		return err
	}
	// The umask can take away bits of the owner too.
	return os.Chmod(dir, 0o700)
}

// commitTar puts the staged files into a tar and renames it to path. The rename
// is the only change at path, so a failure or a cancel before it leaves the
// earlier archive as it was; discard removes what is left. Each staged file is
// removed once it is in the tar, to keep the disk use down.
func (s *stage) commitTar(ctx context.Context, path string) error {
	entries := slices.Clone(s.files)
	slices.SortFunc(entries, func(a, b stagedFile) int {
		return cmp.Compare(filepath.Base(a.final), filepath.Base(b.final))
	})
	tf, err := s.open(path)
	if err != nil {
		return err
	}
	// Unlike the staged files, the tar is renamed into place.
	tf.sync = true
	werr := s.writeTar(ctx, tf.w, entries)
	if werr != nil {
		werr = fmt.Errorf("write %s: %w", path, werr)
	}
	if err := tf.finish(werr); err != nil {
		return err
	}
	// The dump may have taken long, so check the path again before the rename.
	if err := CheckOutput(path, true); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(s.files[tf.idx].tmp, path); err != nil {
		return err
	}
	s.files[tf.idx].renamed = true
	return syncDir(filepath.Dir(path))
}

// writeTar writes entries, in the order given, as a tar to w.
func (s *stage) writeTar(ctx context.Context, w io.Writer, entries []stagedFile) error {
	tw := tar.NewWriter(w)
	mode := int64(cmp.Or(s.mode, tarDefaultMode))
	for _, e := range entries {
		if err := addTarEntry(ctx, tw, e, mode); err != nil {
			return err
		}
		if err := os.Remove(e.tmp); err != nil {
			return err
		}
	}
	return tw.Close()
}

func addTarEntry(ctx context.Context, tw *tar.Writer, e stagedFile, mode int64) (err error) {
	// The umask can take the read bit of the owner away. The file is deleted once
	// it is in the tar, so its mode no longer matters.
	if err := os.Chmod(e.tmp, 0o400); err != nil {
		return err
	}
	f, err := os.Open(e.tmp)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	// Nothing is taken from the file system but the size. PAX writes the bytes of
	// USTAR and adds an extended header only where a long name or size needs one.
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     filepath.Base(e.final),
		Size:     fi.Size(),
		Mode:     mode,
		ModTime:  tarModTime,
		Format:   tar.FormatPAX,
	}); err != nil {
		return err
	}
	_, err = io.CopyN(tw, &ctxReader{ctx, f}, fi.Size())
	return err
}
