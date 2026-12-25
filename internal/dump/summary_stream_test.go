package dump

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc/self/fd")
	}
	return len(entries)
}

// A unit of many parts is read with one file open at a time, so a table split
// into more parts than the process has descriptors does not stop the run.
func TestChainReaderHoldsOneFileOpen(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	var want strings.Builder
	for i := range 300 {
		p := filepath.Join(dir, fmt.Sprintf("%04d", i))
		body := fmt.Sprintf("part %d\n", i)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
		want.WriteString(body)
	}
	base := openFDs(t)
	files := make([]fileRef, len(paths))
	for i, p := range paths {
		files[i] = fileRef{name: filepath.Base(p), path: p, side: sideBefore}
	}
	r := &chainReader{ctx: context.Background(), files: files}
	buf := make([]byte, 5)
	var got strings.Builder
	maxOpen := 0
	for {
		n, err := r.Read(buf)
		got.Write(buf[:n])
		if open := openFDs(t) - base; open > maxOpen {
			maxOpen = open
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if got.String() != want.String() {
		t.Errorf("content differs: %q", got.String())
	}
	if maxOpen > 1 {
		t.Errorf("up to %d files open at once, want at most 1", maxOpen)
	}
	if left := openFDs(t) - base; left != 0 {
		t.Errorf("%d files left open", left)
	}
}

func TestChainReaderReportsAMissingPart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nope")
	r := &chainReader{ctx: context.Background(), files: []fileRef{{name: "nope", path: p, side: sideBefore}}}
	if _, err := io.ReadAll(r); err == nil {
		t.Fatal("want an error for a missing file")
	}
}

func TestChainReaderStopsOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &chainReader{ctx: ctx, files: []fileRef{{name: "unused", path: "unused", side: sideBefore}}}
	if _, err := io.ReadAll(r); err == nil {
		t.Fatal("want an error for a canceled context")
	}
}
