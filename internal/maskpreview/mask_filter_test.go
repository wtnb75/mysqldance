//go:build betterleaks_default

package maskpreview

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// filterSnapshot serves a fixed catalog and the tables of a fakeReader.
type filterSnapshot struct {
	reader *fakeReader
	cat    mask.Catalog
}

func (f filterSnapshot) Use(ctx context.Context, db string) error { return f.reader.Use(ctx, db) }

func (f filterSnapshot) Tables(ctx context.Context) ([]source.TableInfo, []source.Warning, error) {
	tables, err := f.reader.Tables(ctx)
	return tables, nil, err
}

func (f filterSnapshot) EachRow(ctx context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	return f.reader.EachRow(ctx, t, fn)
}

func (f filterSnapshot) MaskCatalog(context.Context, []string) (mask.Catalog, error) {
	return f.cat, nil
}

func (f filterSnapshot) Close() error { return nil }

// mask-preview checks the rules with the logger of the run, so a filter of a
// scan_replace rule that fails to evaluate warns once, naming the rule and the
// kind of filter and never the value, while the preview still shows the masked
// value.
func TestExecuteWarnsOnScanReplaceFilterFailure(t *testing.T) {
	dir := t.TempDir()
	config := `[[rules]]
id = "badfilter"
regex = '''[a-z]+@[a-z]+\.[a-z]+'''
filter = '''findMatch(finding["secret"], "(") == ""'''
`
	if err := os.WriteFile(filepath.Join(dir, "rules.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nrules:\n  d.t.email:\n    use: scan_replace\n    config: rules.toml\n"
	path := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Load(path, mask.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	old := openSnapshot
	openSnapshot = func(context.Context, source.Config, ...string) (snapshot, error) {
		return filterSnapshot{reader: newFake(3), cat: testCatalog()}, nil
	}
	t.Cleanup(func() { openSnapshot = old })

	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	previews, err := Execute(context.Background(), Options{
		Tables: []string{"d.t"}, Rows: 3, Rules: rules, Salt: testSalt(t), Log: log,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(previews) != 1 || len(previews[0].Rows) != 3 {
		t.Fatalf("previews = %+v", previews)
	}
	for _, row := range previews[0].Rows {
		for _, c := range row {
			if c.Column != "d.t.email" {
				t.Errorf("unexpected column %q", c.Column)
			}
			if c.Before == c.After {
				t.Errorf("%s: the value was not masked when the filter failed: %q", c.Column, c.After)
			}
		}
	}
	gotLogs := logs.String()
	if n := strings.Count(gotLogs, "filter expression failed"); n != 1 {
		t.Errorf("%d warnings, want 1:\n%s", n, gotLogs)
	}
	for _, want := range []string{"rule=badfilter", "filter=rule"} {
		if !strings.Contains(gotLogs, want) {
			t.Errorf("warning %q does not contain %q", gotLogs, want)
		}
	}
	if strings.Contains(gotLogs, "real.example") {
		t.Errorf("warning contains a scanned value: %q", gotLogs)
	}
}
