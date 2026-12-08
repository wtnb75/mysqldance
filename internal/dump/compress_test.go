package dump

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/gitgen"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/writer"
)

// Tests of --compress gzip (B-160).

// gunzipBytes returns the contents of a gzip stream.
func gunzipBytes(t *testing.T, data []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func writeString(s string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	}
}

// Both ways of staging a file (create, and open with Close) give a complete
// gzip stream with a header that has no time, name or system in it.
func TestStageGzipWritesCompleteStreamWithFixedHeader(t *testing.T) {
	dir := t.TempDir()
	st := &stage{dir: dir, gzip: true}
	t.Cleanup(func() { _ = st.discard() })
	body := strings.Repeat("INSERT INTO t VALUES (1);\n", 100)

	a, b := filepath.Join(dir, "a.sql.gz"), filepath.Join(dir, "b.sql.gz")
	if err := st.create(a, writeString(body)); err != nil {
		t.Fatal(err)
	}
	tf, err := st.open(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tf, body); err != nil {
		t.Fatal(err)
	}
	if err := tf.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.commit(); err != nil {
		t.Fatal(err)
	}

	// magic, deflate, no flags, no time, XFL of the default level, OS unknown.
	header := []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff}
	for _, path := range []string{a, b} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(data, header) {
			t.Errorf("%s: header = % x, want % x", path, data[:min(len(data), 10)], header)
		}
		if got := gunzipBytes(t, data); got != body {
			t.Errorf("%s: decompressed %d bytes, want %d", path, len(got), len(body))
		}
	}
}

// incompressible returns n bytes of letters that deflate cannot shrink much, the
// same every time.
func incompressible(n int) string {
	b := make([]byte, n)
	x := uint32(1)
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = byte('!' + x>>24%90)
	}
	return string(b)
}

// The end of the stream is written when the file is finished, so a failure there
// is a failed write: nothing appears at the final name. A small file reaches the
// disk in the flush after the compressor is closed; a larger one that the
// compressor still holds fails inside its Close.
func TestStageGzipCloseFailureLeavesNoFile(t *testing.T) {
	// closeAfterWrite writes body, which must not fail yet, and then closes.
	closeAfterWrite := func(body string) func(st *stage, final string) error {
		return func(st *stage, final string) error {
			tf, err := st.open(final)
			if err != nil {
				return err
			}
			if _, err := io.WriteString(tf, body); err != nil {
				t.Fatalf("Write failed before Close: %v", err)
			}
			return tf.Close()
		}
	}
	for name, write := range map[string]func(st *stage, final string) error{
		"create": func(st *stage, final string) error { return st.create(final, writeString("SELECT 1;\n")) },
		"flush":  closeAfterWrite("SELECT 1;\n"),
		// Under one deflate block, and over the buffer once compressed.
		"compressor close": closeAfterWrite(incompressible(12000)),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			final := filepath.Join(dir, "a.sql.gz")
			// The first 10 bytes get through, so a cut file is left to remove.
			st := &stage{dir: dir, gzip: true, wrap: failOn(final)}
			err := write(st, final)
			if err == nil || !strings.Contains(err.Error(), "injected write failure") || !strings.Contains(err.Error(), final) {
				t.Fatalf("err = %v, want the injected write failure naming %s", err, final)
			}
			if err := st.discard(); err != nil {
				t.Fatal(err)
			}
			if got := readFiles(t, dir); len(got) != 0 {
				t.Errorf("files left behind: %q", got)
			}
		})
	}
}

// writeCounter counts the writes that reach it.
type writeCounter struct {
	w io.Writer
	n int
}

func (c *writeCounter) Write(p []byte) (int, error) {
	c.n++
	return c.w.Write(p)
}

// The compressor hands out a few hundred bytes at a time, which must not become
// a system call each.
func TestStageGzipWritesTheFileInLargeChunks(t *testing.T) {
	dir := t.TempDir()
	var c *writeCounter
	st := &stage{dir: dir, gzip: true, wrap: func(_ string, f *os.File) io.Writer {
		c = &writeCounter{w: f}
		return c
	}}
	t.Cleanup(func() { _ = st.discard() })
	// Text that does not compress away: about 1 MiB of different numbers.
	var body strings.Builder
	for i := 0; body.Len() < 1<<20; i++ {
		fmt.Fprintf(&body, "(%d),\n", i*7919%1000003)
	}
	final := filepath.Join(dir, "a.sql.gz")
	if err := st.create(final, writeString(body.String())); err != nil {
		t.Fatal(err)
	}
	if err := st.commit(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(final)
	if err != nil {
		t.Fatal(err)
	}
	if limit := int(info.Size()/4096) + 2; c.n > limit {
		t.Errorf("%d writes for %d bytes, want at most %d", c.n, info.Size(), limit)
	}
}

// A write that failed is reported as it is, without the end of the stream.
func TestStageGzipKeepsTheWriteError(t *testing.T) {
	dir := t.TempDir()
	st := &stage{dir: dir, gzip: true}
	t.Cleanup(func() { _ = st.discard() })
	boom := errors.New("boom")
	if err := st.create(filepath.Join(dir, "a.sql.gz"), func(io.Writer) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("create = %v, want %v", err, boom)
	}
}

// The combinations that do not work are refused before anything is read: there
// is no server here, and the output directory is not made.
func TestRunGzipRefusesGitAndSummary(t *testing.T) {
	for want, set := range map[string]func(*Options){
		"Git":     func(o *Options) { o.Git = &gitgen.Options{} },
		"Summary": func(o *Options) { o.Summary = func(Summary) {} },
	} {
		out := filepath.Join(t.TempDir(), "out")
		opt := Options{Source: source.Config{Host: "127.0.0.1", Port: 1}, DBs: []string{"d"}, OutDir: out, Gzip: true}
		set(&opt)
		err := Run(context.Background(), opt)
		if err == nil || !strings.Contains(err.Error(), "Gzip") || !strings.Contains(err.Error(), want) {
			t.Errorf("Run = %v, want an error about Gzip and %s", err, want)
		}
		if exists(t, out) {
			t.Errorf("%s: the output directory was made", want)
		}
	}
}

// A compressed file of an earlier dump is not read by the summary, so it must not
// report line counts of compressed bytes as exact.
func TestSummarizeDoesNotCountLinesOfCompressedFiles(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlan("shop", []string{"orders"})
	writeAll(t, dir, map[string]string{plan.DataFile("orders") + ".gz": "\n\n\nnot text\n"})
	st := stageAll(t, dir, map[string]string{plan.DataFile("orders"): rowsFile("(1)")})
	sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	var removed []UnitSummary
	for _, u := range sum.Units {
		if u.Status == StatusRemoved {
			removed = append(removed, u)
		}
	}
	if len(removed) != 1 || removed[0].Added != 0 || removed[0].Removed != 0 || removed[0].Exact || !removed[0].Unread || removed[0].FilesBefore != 1 {
		t.Errorf("removed units = %+v, want one without counts that is not exact", removed)
	}
}

// planFiles takes the names of the run from Options.Gzip.
func TestPlanFilesUsesGzipNames(t *testing.T) {
	for _, gz := range []bool{false, true} {
		opt := Options{Gzip: gz, Writer: writer.NewMySQL(datafile.Options{}), Log: slog.New(slog.DiscardHandler)}
		schema := writer.Schema{DB: "d", Tables: []source.TableInfo{{Name: "t"}}}
		plan, err := planFiles(opt, "d", schema, map[string]string{})
		if err != nil {
			t.Fatal(err)
		}
		want := naming.SchemaFile("d")
		if gz {
			want += ".gz"
		}
		if got := plan.SchemaFile(); got != want {
			t.Errorf("Gzip %v: SchemaFile = %q, want %q", gz, got, want)
		}
	}
}
