package dump

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

func dumpText(t *testing.T, dir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no dump files: %v", err)
	}
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	return all.String()
}

// A column whose COMMENT holds @mask:NAME is transformed with no rules file
// (B-194); a rule of the file for the column wins over its tag; a tag that
// cannot be read stops the run before OutDir is touched, naming the column and
// not the COMMENT.
func TestMaskDumpTagsFromColumnComments(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "USE "+db,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(60) COMMENT 'login mail @mask:hash_email(host=example.com) end', name VARCHAR(40) COMMENT '@mask:keep', city VARCHAR(40))",
		"INSERT INTO users VALUES (1,'alice@real.example','Alice Smith','Tokyo')")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "out")
	var log bytes.Buffer
	if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, MaskSalt: &salt, Log: testLogger(&log)}); err != nil {
		t.Fatal(err)
	}
	dumped := dumpText(t, dir)
	if strings.Contains(dumped, "alice@real.example") || !strings.Contains(dumped, "@example.com") || !strings.Contains(dumped, "Alice Smith") {
		t.Errorf("the tagged column was not masked, or the keep column was:\n%s", dumped)
	}
	if !strings.Contains(dumped, "@mask:hash_email") {
		t.Error("the COMMENT is expected to stay in the schema file")
	}
	if !strings.Contains(dumped, mask.MarkerPrefix) {
		t.Error("the files of a masked run carry the marker")
	}

	// The file wins over the tag, with an Info log.
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  "+db+".users.email:\n    use: fixed\n    value: fixed@example.org\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(t.TempDir(), "out")
	log.Reset()
	if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Mask: rules, MaskSalt: &salt, Log: testLogger(&log)}); err != nil {
		t.Fatal(err)
	}
	if d := dumpText(t, dir); !strings.Contains(d, "fixed@example.org") || strings.Contains(d, "alice@real.example") {
		t.Errorf("the rules file did not win:\n%s", d)
	}
	if !strings.Contains(log.String(), "mask tag ignored") {
		t.Errorf("no Info log for the ignored tag:\n%s", log.String())
	}

	// A tag that needs a salt, with none: the usual error, and no output.
	dir = filepath.Join(t.TempDir(), "out")
	err = Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&bytes.Buffer{})})
	if err == nil || !strings.Contains(err.Error(), "needs a salt") {
		t.Errorf("without a salt: %v", err)
	}
	if _, statErr := os.Stat(dir); statErr == nil {
		t.Error("OutDir was created")
	}

	// A bad tag: the error names the column, never the COMMENT or the value.
	e.exec(t, "ALTER TABLE "+db+".users MODIFY city VARCHAR(40) COMMENT 'pw=SECRET @mask:no_such_transform'")
	dir = filepath.Join(t.TempDir(), "out")
	err = Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, MaskSalt: &salt, Log: testLogger(&bytes.Buffer{})})
	if err == nil || !strings.Contains(err.Error(), db+".users.city") || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "no_such_transform") {
		t.Errorf("bad tag: %v", err)
	}
	if _, statErr := os.Stat(dir); statErr == nil {
		t.Error("OutDir was created")
	}
}
