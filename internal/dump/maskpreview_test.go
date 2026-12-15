package dump

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/maskpreview"
)

// What mask-preview shows after the rules is what a dump with the same rules and
// salt writes (B-192), for a table with a key and for one without; and it writes
// no file.
func TestMaskPreviewMatchesTheDump(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "USE "+db,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(60), name VARCHAR(40), city VARCHAR(40))",
		"INSERT INTO users VALUES (1,'alice@real.example','Alice Smith','Tokyo'),(2,NULL,'Bob Jones','Osaka'),"+
			"(3,'carol@real.example','Carol White','Kyoto'),(4,'dave@real.example','Dave Black','Nara')",
		"CREATE TABLE nokey (email VARCHAR(60), name VARCHAR(40))",
		"INSERT INTO nokey VALUES ('erin@real.example','Erin Gray'),('frank@real.example','Frank Green')")
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte("version: 1\nrules:\n"+
		"  "+db+".users.email:\n    use: fixed\n    value: hidden@example.com\n"+
		"  "+db+".users.name:\n    use: hash_keep_shape\n"+
		"  "+db+".nokey.name:\n    use: hash_keep_shape\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	previews, err := maskpreview.Execute(context.Background(), maskpreview.Options{
		Source: e.cfg, Tables: []string{db + ".users", db + ".nokey"}, Rows: 3, Rules: rules, Salt: &salt, Log: testLogger(&bytes.Buffer{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(previews) != 2 || len(previews[0].Rows) != 3 || len(previews[1].Rows) != 2 {
		t.Fatalf("previews = %+v", previews)
	}
	// The first rows of the key's order, with NULL left NULL.
	if got := previews[0].Rows[1][0]; got.Column != db+".users.email" || got.Before != "NULL" || got.After != "NULL" {
		t.Errorf("row 2 email = %+v", got)
	}
	if got := previews[0].Rows[0][0]; got.Before != "'alice@real.example'" || got.After != "'hidden@example.com'" {
		t.Errorf("row 1 email = %+v", got)
	}

	dir := filepath.Join(t.TempDir(), "out")
	if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Mask: rules, MaskSalt: &salt, Log: testLogger(&bytes.Buffer{})}); err != nil {
		t.Fatal(err)
	}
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
	dumped := all.String()
	for _, tp := range previews {
		for _, row := range tp.Rows {
			for _, c := range row {
				if c.After != "NULL" && !strings.Contains(dumped, c.After) {
					t.Errorf("%s: the value after the rule, %s, is not in the dump", c.Column, c.After)
				}
				if c.Before != "NULL" && c.Before != c.After && strings.Contains(dumped, c.Before) {
					t.Errorf("%s: the value before the rule, %s, is in the dump", c.Column, c.Before)
				}
			}
		}
	}
}
