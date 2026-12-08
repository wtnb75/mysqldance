package dump

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/writer"
)

// Integration tests of --archive tar (B-161), skipped without a server.

func TestArchiveDump(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	db := e.threeTables(t)
	// A table without a key goes through the sort, whose scratch files are in the
	// temporary directory of the archive.
	e.exec(t, "CREATE TABLE nokey (v INT)", "INSERT INTO nokey VALUES (2), (1)")
	plain := t.TempDir()
	e.dump(t, plain, db)
	want := readFiles(t, plain)

	dir := t.TempDir()
	path := filepath.Join(dir, "dump.tar")
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: path, Archive: true}
	run := func() []byte {
		t.Helper()
		if err := Run(context.Background(), opt); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := run()
	got := map[string]string{}
	for _, entry := range readTar(t, path) {
		got[entry.hdr.Name] = entry.body
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("archive differs from the directory output:\n got %q\nwant %q", got, want)
	}
	if !bytes.Equal(run(), first) {
		t.Error("two runs made different archives")
	}
	if names := dirEntries(t, dir); !reflect.DeepEqual(names, []string{"dump.tar", "dump.tar.lock"}) {
		t.Errorf("the directory holds %q", names)
	}
}

// A failed run and a canceled one (as SIGINT and SIGTERM cancel it) leave the
// earlier archive complete and no temporary file.
func TestArchiveFailureKeepsPreviousArchive(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	db := e.threeTables(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "dump.tar")
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: path, Archive: true}
	if err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO a VALUES (10)")
	check := func(what string) {
		t.Helper()
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
			t.Errorf("%s: the previous archive changed (%v)", what, err)
		}
		if names := dirEntries(t, dir); !reflect.DeepEqual(names, []string{"dump.tar", "dump.tar.lock"}) {
			t.Errorf("%s: the directory holds %q", what, names)
		}
	}
	dataB := filepath.Join(path, naming.DataFile(db, "b"))

	failed := opt
	failed.FileWriter = failOn(dataB)
	if err := Run(context.Background(), failed); err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("Run = %v, want the injected write failure", err)
	}
	check("write failure")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := opt
	canceled.FileWriter = func(p string, f *os.File) io.Writer {
		if p == dataB {
			cancel()
		}
		return f
	}
	if err := Run(ctx, canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	check("cancel")
}

// The global read lock a non-InnoDB table needs is released before the tar is
// put together, which reads and writes every byte of the dump again.
func TestArchiveReleasesLockBeforeTar(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	db := e.threeTables(t)
	e.exec(t, "CREATE TABLE m (id INT PRIMARY KEY) ENGINE=MyISAM", "INSERT INTO m VALUES (1)")
	path := filepath.Join(t.TempDir(), "dump.tar")
	var logs bytes.Buffer
	var atTar string
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: path, Archive: true,
		Log: slog.New(slog.NewTextHandler(&logs, nil)),
		FileWriter: func(p string, f *os.File) io.Writer {
			if p == path {
				atTar = logs.String()
			}
			return f
		}}
	if err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(atTar, "global read lock released") {
		t.Errorf("the lock was still held when the tar was started; log until then:\n%s", atTar)
	}
}

// "link/.." means one place in every step, as in the directory output: the path
// is cleaned as text, so the temporary files and the archive are together.
func TestArchivePathThroughSymlinkAndDotDot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	db := e.threeTables(t)
	dir, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(elsewhere, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "sub"), filepath.Join(dir, "link")); err != nil {
		t.Skip("no symlinks:", err)
	}
	sep := string(filepath.Separator)
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: dir + sep + "link" + sep + ".." + sep + "x.tar", Archive: true}
	if err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	if names := dirEntries(t, dir); !reflect.DeepEqual(names, []string{"link", "x.tar", "x.tar.lock"}) {
		t.Errorf("the directory holds %q", names)
	}
	if names := dirEntries(t, elsewhere); !reflect.DeepEqual(names, []string{"sub"}) {
		t.Errorf("the other side of the link holds %q", names)
	}
}

// The snapshot ends before the tar is written. A failure to end it is reported
// as for the directory output: the dump is complete, so it is put in place, and
// the run fails.
func TestArchiveSnapshotCloseFailureStillCommits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	db := e.threeTables(t)
	path := filepath.Join(t.TempDir(), "dump.tar")
	// The constraints file is written after every row was read.
	constraints := filepath.Join(path, db+".90-constraints.sql")
	killed := 0
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: path, Archive: true,
		Writer: writer.NewPostgres(datafile.Options{}),
		FileWriter: func(p string, f *os.File) io.Writer {
			if p == constraints {
				killed = e.killOthersOn(t, db)
			}
			return f
		}}
	err := Run(context.Background(), opt)
	if killed == 0 {
		t.Fatal("no connection of the dump was killed")
	}
	if err == nil {
		t.Error("Run = nil, want the error of closing the snapshot")
	}
	if len(readTar(t, path)) == 0 {
		t.Error("the archive is empty")
	}
}

// killOthersOn kills every connection that has db as its database, but the
// administrative one, and returns how many.
func (e *env) killOthersOn(t *testing.T, db string) int {
	t.Helper()
	rows, err := e.admin.QueryContext(context.Background(),
		"SELECT ID FROM information_schema.PROCESSLIST WHERE DB = ? AND ID <> CONNECTION_ID()", db)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		e.exec(t, fmt.Sprintf("KILL %d", id))
	}
	return len(ids)
}
