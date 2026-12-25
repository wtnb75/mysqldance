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
	"reflect"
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

// Gzip cannot be combined with Git: git cannot delta compressed files.
func TestRunGzipRefusesGit(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	opt := Options{Source: source.Config{Host: "127.0.0.1", Port: 1}, DBs: []string{"d"}, OutDir: out, Gzip: true, Git: &gitgen.Options{}}
	err := Run(context.Background(), opt)
	if err == nil || !strings.Contains(err.Error(), "Gzip") || !strings.Contains(err.Error(), "Git") {
		t.Errorf("Run = %v, want an error about Gzip and Git", err)
	}
	if exists(t, out) {
		t.Error("the output directory was made")
	}
}

// gzipText compresses body with the given level.
func gzipText(t *testing.T, body string, level int) string {
	t.Helper()
	var b bytes.Buffer
	zw, err := gzip.NewWriterLevel(&b, level)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(zw, body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// stageAllGzip stages the files under temporary names as a gzip run does.
func stageAllGzip(t *testing.T, dir string, files map[string]string) *stage {
	t.Helper()
	st := &stage{dir: dir, gzip: true}
	t.Cleanup(func() { _ = st.discard() })
	for name, body := range files {
		if err := st.create(filepath.Join(dir, name), writeString(body)); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// The summary of a gzip run compares the decompressed contents, so the counts
// of each table are those of a run without compression (B-263).
func TestSummarizeGzipMatchesUncompressed(t *testing.T) {
	plain := naming.NewPlan("shop", []string{"orders", "users"})
	gz := naming.NewPlanWith("shop", []string{"orders", "users"}, naming.PlanOptions{Gzip: true})
	before := map[string]string{
		plain.SchemaFile():       "CREATE TABLE x;\n",
		plain.DataFile("orders"): rowsFile("(1)", "(2)", "(3)"),
		plain.DataFile("users"):  rowsFile("(1)"),
	}
	after := map[string]string{
		plain.SchemaFile():       "CREATE TABLE x;\n",
		plain.DataFile("orders"): rowsFile("(1)", "(3)", "(4)", "(5)"),
		plain.DataFile("users"):  rowsFile("(1)"),
	}
	run := func(plan *naming.Plan, compressed bool) []unitWant {
		dir := t.TempDir()
		beforeFiles := map[string]string{}
		afterFiles := map[string]string{}
		for name, body := range before {
			if compressed {
				beforeFiles[name+".gz"] = gzipText(t, body, gzip.DefaultCompression)
			} else {
				beforeFiles[name] = body
			}
		}
		for name, body := range after {
			if compressed {
				afterFiles[name+".gz"] = body
			} else {
				afterFiles[name] = body
			}
		}
		writeAll(t, dir, beforeFiles)
		var st *stage
		if compressed {
			st = stageAllGzip(t, dir, afterFiles)
		} else {
			st = stageAll(t, dir, afterFiles)
		}
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range sum.Units {
			if !u.Exact {
				t.Errorf("%s/%s is not exact", u.Kind, u.Table)
			}
		}
		return gotUnits(sum)
	}
	want := []unitWant{
		{"shop", naming.KindSchema, "", StatusUnchanged, 0, 0, 1, 1},
		{"shop", naming.KindData, "orders", StatusChanged, 2, 1, 1, 1},
		{"shop", naming.KindData, "users", StatusUnchanged, 0, 0, 1, 1},
	}
	if got := run(plain, false); !reflect.DeepEqual(got, want) {
		t.Errorf("plain units:\n got %+v\nwant %+v", got, want)
	}
	if got := run(gz, true); !reflect.DeepEqual(got, want) {
		t.Errorf("gzip units:\n got %+v\nwant %+v", got, want)
	}
}

// Switching --compress in either direction compares the earlier file with the
// new file as one unit, by their decompressed contents (B-263).
func TestSummarizeAcrossCompressionSwitch(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		beforeGzip, afterGzip bool
	}{
		{"none to gzip", false, true},
		{"gzip to none", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain := naming.NewPlan("shop", []string{"orders"})
			gz := naming.NewPlanWith("shop", []string{"orders"}, naming.PlanOptions{Gzip: true})
			beforePlan, afterPlan := plain, plain
			if tc.beforeGzip {
				beforePlan = gz
			}
			if tc.afterGzip {
				afterPlan = gz
			}
			dir := t.TempDir()
			beforeBody := rowsFile("(1)", "(2)")
			if tc.beforeGzip {
				writeAll(t, dir, map[string]string{beforePlan.DataFile("orders"): gzipText(t, beforeBody, gzip.DefaultCompression)})
			} else {
				writeAll(t, dir, map[string]string{beforePlan.DataFile("orders"): beforeBody})
			}
			afterFiles := map[string]string{afterPlan.DataFile("orders"): rowsFile("(1)", "(2)", "(3)")}
			var st *stage
			if tc.afterGzip {
				st = stageAllGzip(t, dir, afterFiles)
			} else {
				st = stageAll(t, dir, afterFiles)
			}
			sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": afterPlan}, st.files)
			if err != nil {
				t.Fatal(err)
			}
			want := []unitWant{{"shop", naming.KindData, "orders", StatusChanged, 1, 0, 1, 1}}
			if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
				t.Errorf("units: got %+v, want %+v", got, want)
			}
			if !sum.Units[0].Exact {
				t.Error("the unit is not exact")
			}
		})
	}
}

// When the 3 bytes of ".gz" change how a name is shortened, the earlier and the
// new file have different names, so they are two units: removed and added, as
// for any other change of a name's spelling (B-263).
func TestSummarizeAcrossCompressionSwitchShortenedName(t *testing.T) {
	db, table := strings.Repeat("d", 120), strings.Repeat("t", 120)
	plain := naming.NewPlan(db, []string{table})
	gz := naming.NewPlanWith(db, []string{table}, naming.PlanOptions{Gzip: true})
	if plain.DBShortened() || !gz.DBShortened() {
		t.Fatal("the test needs the database part to be shortened by .gz only")
	}
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{plain.DataFile(table): rowsFile("(1)", "(2)")})
	st := stageAllGzip(t, dir, map[string]string{gz.DataFile(table): rowsFile("(1)", "(2)", "(3)")})
	sum, err := summarize(context.Background(), dir, []string{db}, map[string]*naming.Plan{db: gz}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{
		{db, naming.KindData, table, StatusRemoved, 0, 2, 1, 0},
		{db, naming.KindData, table, StatusAdded, 3, 0, 0, 1},
	}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units: got %+v, want %+v", got, want)
	}
}

// The compressed bytes depend on the compressor, so equal contents in different
// gzip streams are unchanged (B-263).
func TestSummarizeComparesDecompressedBytes(t *testing.T) {
	plan := naming.NewPlanWith("shop", []string{"orders"}, naming.PlanOptions{Gzip: true})
	body := rowsFile("(1)", "(2)")
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{
		plan.DataFile("orders"): gzipText(t, body, gzip.BestCompression),
	})
	st := stageAllGzip(t, dir, map[string]string{plan.DataFile("orders"): body})
	sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
	if err != nil {
		t.Fatal(err)
	}
	want := []unitWant{{"shop", naming.KindData, "orders", StatusUnchanged, 0, 0, 1, 1}}
	if got := gotUnits(sum); !reflect.DeepEqual(got, want) {
		t.Errorf("units: got %+v, want %+v", got, want)
	}
}

// A .gz that cannot be decompressed is reported as unparsed with inexact
// counts, and the comparison does not fail (B-263). A new uncompressed file of
// the same table is then compared on its own.
func TestSummarizeReportsUndecompressibleGzip(t *testing.T) {
	t.Run("earlier", func(t *testing.T) {
		dir := t.TempDir()
		plan := naming.NewPlan("shop", []string{"orders"})
		writeAll(t, dir, map[string]string{plan.DataFile("orders") + ".gz": "not a gzip stream\n"})
		st := stageAllGzip(t, dir, map[string]string{plan.DataFile("orders") + ".gz": rowsFile("(1)")})
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		var unparsed []UnitSummary
		for _, u := range sum.Units {
			if u.Unread {
				unparsed = append(unparsed, u)
			}
		}
		if len(unparsed) != 1 || unparsed[0].Kind != kindUnparsed || unparsed[0].Table != plan.DataFile("orders")+".gz" ||
			unparsed[0].Status != StatusRemoved || unparsed[0].Exact || unparsed[0].Added != 0 || unparsed[0].Removed != 0 {
			t.Errorf("unread units = %+v, want one removed unparsed unit without exact counts", unparsed)
		}
	})
	t.Run("new", func(t *testing.T) {
		dir := t.TempDir()
		plan := naming.NewPlan("shop", []string{"orders"})
		writeAll(t, dir, map[string]string{plan.DataFile("orders") + ".gz": gzipText(t, rowsFile("(1)"), gzip.DefaultCompression)})
		// Stage a corrupt .gz under the table's compressed name.
		st := &stage{dir: dir}
		t.Cleanup(func() { _ = st.discard() })
		if err := st.create(filepath.Join(dir, plan.DataFile("orders")+".gz"), writeString("not a gzip stream\n")); err != nil {
			t.Fatal(err)
		}
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		var unparsed []UnitSummary
		for _, u := range sum.Units {
			if u.Unread {
				unparsed = append(unparsed, u)
			}
		}
		if len(unparsed) != 1 || unparsed[0].Kind != kindUnparsed || unparsed[0].Status != StatusAdded || unparsed[0].Exact {
			t.Errorf("unread units = %+v, want one added unparsed unit without exact counts", unparsed)
		}
	})
	// A stream missing its footer still yields every decompressed byte, but
	// gzip reports io.ErrUnexpectedEOF. It must not pass for the end of a file
	// whose bytes match the other side.
	t.Run("truncated footer", func(t *testing.T) {
		dir := t.TempDir()
		plan := naming.NewPlan("shop", []string{"orders"})
		body := rowsFile("(1)")
		writeAll(t, dir, map[string]string{plan.DataFile("orders"): body})
		z := gzipText(t, body, gzip.DefaultCompression)
		st := &stage{dir: dir}
		t.Cleanup(func() { _ = st.discard() })
		name := plan.DataFile("orders") + ".gz"
		if err := st.create(filepath.Join(dir, name), func(w io.Writer) error {
			_, err := io.WriteString(w, z[:len(z)-8])
			return err
		}); err != nil {
			t.Fatal(err)
		}
		sum, err := summarize(context.Background(), dir, []string{"shop"}, map[string]*naming.Plan{"shop": plan}, st.files)
		if err != nil {
			t.Fatal(err)
		}
		var unparsed []UnitSummary
		for _, u := range sum.Units {
			if u.Unread {
				unparsed = append(unparsed, u)
			}
			if u.Status == StatusUnchanged {
				t.Errorf("the truncated .gz was reported as unchanged: %+v", u)
			}
		}
		if len(unparsed) != 1 || unparsed[0].Kind != kindUnparsed || unparsed[0].Table != name ||
			unparsed[0].Status != StatusAdded || unparsed[0].Exact {
			t.Errorf("unread units = %+v, want one added unparsed unit without exact counts", unparsed)
		}
	})
}

// A .gz that cannot be decompressed is not read, so it must not report line
// counts of its bytes as exact.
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
