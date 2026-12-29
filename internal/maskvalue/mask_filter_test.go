//go:build betterleaks_default

package maskvalue

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/source"
)

// filterSnapshot is what Execute reads from a server, with a fixed catalog.
type filterSnapshot struct{ cat mask.Catalog }

func (f filterSnapshot) MaskCatalog(context.Context, []string) (mask.Catalog, error) {
	return f.cat, nil
}

func (f filterSnapshot) Close() error { return nil }

// mask-value checks the rules with the logger of the run, so a filter of a
// scan_replace rule that fails to evaluate warns once, naming the rule and the
// kind of filter and never the value, while each line is still masked.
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
	src := "version: 1\nrules:\n  shop.users.email:\n    use: scan_replace\n    config: rules.toml\n"
	path := filepath.Join(dir, "rules.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Load(path, mask.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	old := openSnapshot
	openSnapshot = func(context.Context, source.Config, ...string) (snapshot, error) {
		return filterSnapshot{catalog()}, nil
	}
	t.Cleanup(func() { openSnapshot = old })

	var logs, out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	values := "alice@example.com\nbob@example.com\n"
	err = Execute(context.Background(), Options{
		Column: "shop.users.email", Rules: rules, Salt: &salt,
		In: strings.NewReader(values), Out: &out, Log: log,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), out.String())
	}
	for i, line := range lines {
		if line == "" || strings.Contains(line, "alice@example.com") || strings.Contains(line, "bob@example.com") {
			t.Errorf("line %d was not masked: %q", i+1, line)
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
	if strings.Contains(gotLogs, "alice@example.com") || strings.Contains(gotLogs, "bob@example.com") {
		t.Errorf("warning contains a scanned value: %q", gotLogs)
	}
}
