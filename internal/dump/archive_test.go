package dump

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"mysqldance/internal/gitgen"
	"mysqldance/internal/source"
)

// Tests of --archive tar (B-161) that need no server.

// stageArchive stages files (name -> contents) for the archive at path, in the
// order given, as a run does.
func stageArchive(t *testing.T, path string, mode os.FileMode, files [][2]string) *stage {
	t.Helper()
	st := &stage{dir: archiveTempDir(path), mode: mode}
	if err := prepareArchiveTemp(slog.New(slog.DiscardHandler), st.dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		err := st.create(filepath.Join(path, f[0]), func(w io.Writer) error {
			_, err := io.WriteString(w, f[1])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return st
}

type tarEntry struct {
	hdr  *tar.Header
	body string
}

func readTar(t *testing.T, path string) []tarEntry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []tarEntry
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tarEntry{hdr, string(body)})
	}
}

func TestCommitTarFixedHeadersInByteOrder(t *testing.T) {
	long := "d.10-data." + strings.Repeat("%E3%81%82", 20) + ".sql" // over the 100 bytes of USTAR
	files := [][2]string{{"d.10-data.b.sql", "b\n"}, {long, "long\n"}, {"d.10-data.B.sql", ""}, {"d.00-schema.sql", "schema\n"}}
	for _, c := range []struct {
		mode os.FileMode
		want int64
	}{{0, 0o644}, {0o600, 0o600}} {
		path := filepath.Join(t.TempDir(), "dump.tar")
		st := stageArchive(t, path, c.mode, files)
		if err := st.commitTar(context.Background(), path); err != nil {
			t.Fatal(err)
		}
		var names []string
		bodies := map[string]string{}
		for _, e := range readTar(t, path) {
			h := e.hdr
			names = append(names, h.Name)
			bodies[h.Name] = e.body
			if h.Typeflag != tar.TypeReg || h.Mode != c.want || h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" {
				t.Errorf("%s: header = %+v, want a regular file, mode %o and no owner", h.Name, h, c.want)
			}
			if want := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC); !h.ModTime.Equal(want) {
				t.Errorf("%s: ModTime = %v, want %v", h.Name, h.ModTime, want)
			}
		}
		wantNames := []string{"d.00-schema.sql", long, "d.10-data.B.sql", "d.10-data.b.sql"}
		if !reflect.DeepEqual(names, wantNames) {
			t.Errorf("names = %q, want %q", names, wantNames)
		}
		for _, f := range files {
			if bodies[f[0]] != f[1] {
				t.Errorf("%s: contents = %q, want %q", f[0], bodies[f[0]], f[1])
			}
		}
		if c.mode != 0 {
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != c.mode {
				t.Errorf("archive mode = %o, want %o", fi.Mode().Perm(), c.mode)
			}
		}
		if err := st.discard(); err != nil {
			t.Fatal(err)
		}
		if left := dirEntries(t, st.dir); len(left) != 0 {
			t.Errorf("temporary files left: %q", left)
		}
	}
}

// The order in which the files were staged and their times on the file system
// do not reach the archive.
func TestCommitTarIsDeterministic(t *testing.T) {
	build := func(files [][2]string, mtime time.Time) []byte {
		path := filepath.Join(t.TempDir(), "dump.tar")
		st := stageArchive(t, path, 0, files)
		for _, f := range st.files {
			if err := os.Chtimes(f.tmp, mtime, mtime); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.commitTar(context.Background(), path); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a := build([][2]string{{"a.sql", "1\n"}, {"b.sql", "2\n"}}, time.Unix(1_000_000_000, 0))
	b := build([][2]string{{"b.sql", "2\n"}, {"a.sql", "1\n"}}, time.Unix(1_500_000_000, 0))
	if !bytes.Equal(a, b) {
		t.Error("two archives of the same files differ")
	}
}

// The same files committed into a directory and into a tar have the same names
// and contents.
func TestCommitTarMatchesDirectoryOutput(t *testing.T) {
	files := [][2]string{{"d.10-data.t.sql", "INSERT\n"}, {"d.00-schema.sql", "schema\n"}, {"d.20-triggers.sql", ""}}
	dir := t.TempDir()
	plain := &stage{dir: dir}
	for _, f := range files {
		err := plain.create(filepath.Join(dir, f[0]), func(w io.Writer) error {
			_, err := io.WriteString(w, f[1])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := plain.commit(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "dump.tar")
	if err := stageArchive(t, path, 0, files).commitTar(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range readTar(t, path) {
		got[e.hdr.Name] = e.body
	}
	if want := readFiles(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("tar = %q, directory = %q", got, want)
	}
}

// Whatever fails before the rename, the earlier archive stays byte for byte.
func TestCommitTarFailureKeepsEarlierArchive(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, c := range map[string]struct {
		ctx    context.Context
		damage func(t *testing.T, st *stage)
		want   error
	}{
		"missing staged file": {context.Background(), func(t *testing.T, st *stage) {
			if err := os.Remove(st.files[1].tmp); err != nil {
				t.Fatal(err)
			}
		}, os.ErrNotExist},
		"canceled": {canceled, func(*testing.T, *stage) {}, context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dump.tar")
			if err := os.WriteFile(path, []byte("earlier"), 0o644); err != nil {
				t.Fatal(err)
			}
			st := stageArchive(t, path, 0, [][2]string{{"a.sql", "1\n"}, {"b.sql", "2\n"}})
			c.damage(t, st)
			err := st.commitTar(c.ctx, path)
			if !errors.Is(err, c.want) {
				t.Errorf("commitTar = %v, want %v", err, c.want)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != "earlier" {
				t.Errorf("earlier archive = %q, %v", b, err)
			}
			if err := st.discard(); err != nil {
				t.Fatal(err)
			}
			if left := dirEntries(t, st.dir); len(left) != 0 {
				t.Errorf("temporary files left: %q", left)
			}
		})
	}
}

// Two archives in one directory share neither the lock nor the temporary files,
// and a dump into that directory does not sweep them.
func TestArchivesInOneDirectoryAreIndependent(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.tar"), filepath.Join(dir, "b.tar")
	unlockA, err := lockArchive(a)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unlockA() }()
	if _, err := lockArchive(a); !errors.Is(err, errArchiveBusy) {
		t.Errorf("second lock of a = %v, want errArchiveBusy", err)
	}
	unlockB, err := lockArchive(b)
	if err != nil {
		t.Fatalf("lock of b while a is locked: %v", err)
	}
	defer func() { _ = unlockB() }()
	if _, err := os.Stat(a + ".lock"); err != nil {
		t.Errorf("lock file of a: %v", err)
	}

	sta := stageArchive(t, a, 0, [][2]string{{"d.00-schema.sql", "a\n"}})
	log := slog.New(slog.DiscardHandler)
	if err := prepareArchiveTemp(log, archiveTempDir(b)); err != nil {
		t.Fatal(err)
	}
	if err := sweepTemps(log, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sta.files[0].tmp); err != nil {
		t.Errorf("a temporary file of a was swept: %v", err)
	}
	// The next run of the same archive does sweep what a killed one left.
	if err := prepareArchiveTemp(log, sta.dir); err != nil {
		t.Fatal(err)
	}
	if left := dirEntries(t, sta.dir); len(left) != 0 {
		t.Errorf("left after the sweep: %q", left)
	}
}

func TestArchiveTempDirFitsLongNames(t *testing.T) {
	got := archiveTempDir(filepath.Join("backups", strings.Repeat("x", 250)))
	if filepath.Dir(got) != "backups" || len(filepath.Base(got)) > 64 || isTempName(filepath.Base(got)) {
		t.Errorf("archiveTempDir = %q", got)
	}
}

func TestPrepareArchiveTempRefusesSymlinkAndFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skip("no symlinks:", err)
	}
	for _, p := range []string{file, link} {
		if err := prepareArchiveTemp(slog.New(slog.DiscardHandler), p); err == nil {
			t.Errorf("prepareArchiveTemp(%s) = nil, want an error", p)
		}
	}
}

// A directory that was there already may be someone else's or open to others, so
// it is not used as it is: it is replaced by a new one.
func TestPrepareArchiveTempReplacesLeftoverDirectory(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	tmp := filepath.Join(t.TempDir(), "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".mysqldance-0001.tmp"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := prepareArchiveTemp(log, tmp); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 || len(dirEntries(t, tmp)) != 0 {
		t.Errorf("mode %o, entries %q", fi.Mode().Perm(), dirEntries(t, tmp))
	}
	// A file that no run of the tool wrote is not deleted.
	other := filepath.Join(tmp, "other")
	if err := os.WriteFile(other, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := prepareArchiveTemp(log, tmp); err == nil {
		t.Error("prepareArchiveTemp = nil, want an error")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error(err)
	}
}

func TestCheckOutput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	for _, c := range []struct {
		path    string
		archive bool
		want    string // "" = accepted
	}{
		{missing, false, ""},
		{dir, false, ""},
		{file, false, "not a directory"},
		{file + "/", false, "not a directory"},
		{file + "/.", false, "not a directory"},
		{missing, true, ""},
		{file, true, ""},
		{dir, true, "not a regular file"},
		{missing + string(filepath.Separator), true, "names a directory"},
		{filepath.Join(dir, "x.lock"), true, ".lock"},
		// Names that would only fail after the whole dump was read.
		{missing + "/.", true, "names a directory"},
		{missing + "/..", true, "names a directory"},
		{filepath.Join(dir, strings.Repeat("x", 251)), true, "too long"},
		{filepath.Join(dir, strings.Repeat("x", 250)), true, ""},
		// A dump into the same directory would sweep such an archive away.
		{filepath.Join(dir, ".mysqldance-daily.tmp"), true, "temporary file"},
	} {
		err := CheckOutput(c.path, c.archive)
		if c.want == "" && err != nil {
			t.Errorf("CheckOutput(%q, %v) = %v", c.path, c.archive, err)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("CheckOutput(%q, %v) = %v, want %q", c.path, c.archive, err, c.want)
		}
	}
}

// Wrong settings are refused before anything is read: there is no server here,
// and nothing is made next to the output path.
func TestRunArchiveRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(o *Options)
		want []string
	}{
		"git":        {func(o *Options) { o.Git = &gitgen.Options{} }, []string{"Archive", "Git"}},
		"gzip":       {func(o *Options) { o.Gzip = true }, []string{"Archive", "Gzip"}},
		"summary":    {func(o *Options) { o.Summary = func(Summary) {} }, []string{"Archive", "Summary"}},
		"directory":  {func(o *Options) { o.OutDir = filepath.Dir(o.OutDir) }, []string{"not a regular file"}},
		"plain file": {func(o *Options) { o.Archive = false }, []string{"not a directory"}},
	} {
		dir := t.TempDir()
		out := filepath.Join(dir, "dump.tar")
		if err := os.WriteFile(out, []byte("earlier"), 0o644); err != nil {
			t.Fatal(err)
		}
		opt := Options{Source: source.Config{Host: "127.0.0.1", Port: 1}, DBs: []string{"d"}, OutDir: out, Archive: true}
		c.set(&opt)
		err := Run(context.Background(), opt)
		for _, want := range c.want {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: Run = %v, want an error about %s", name, err, want)
			}
		}
		if left := dirEntries(t, dir); !reflect.DeepEqual(left, []string{"dump.tar"}) {
			t.Errorf("%s: the directory holds %q", name, left)
		}
	}
}
