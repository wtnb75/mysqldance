package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/latin1"
	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// --latin1-as-utf8 with --target mysql is refused until B-127 rewrites the schema
// (B-126): the values alone would turn into "?" on restore. The check comes before
// anything connects or touches the output directory, so it needs no server.
func TestLatin1AsUTF8WithMySQLTargetIsRefused(t *testing.T) {
	for name, w := range map[string]writer.Writer{
		"default writer": nil,
		"explicit mysql": writer.NewMySQL(datafile.Options{}),
		"mysql, definer": writer.NewMySQL(datafile.Options{}).WithKeepDefiner(true),
	} {
		dir := filepath.Join(t.TempDir(), "out")
		err := Run(context.Background(), Options{DBs: []string{"d"}, OutDir: dir, Writer: w, Latin1AsUTF8: []string{"d.t.a"}})
		if err == nil || !strings.Contains(err.Error(), "--latin1-as-utf8") || !strings.Contains(err.Error(), "--target mysql") {
			t.Errorf("%s: err = %v, want one saying --latin1-as-utf8 does not work with --target mysql", name, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the output directory was touched (stat err = %v)", name, err)
		}
	}
}

// The values of a flagged column are UTF-8 text, so the masks (which decide what a
// column may hold from its character set) must see utf8mb4, in the rows and in the
// catalog the rules are checked against.
func TestLatin1AsUTF8ColumnsAreUTF8ToTheMask(t *testing.T) {
	set := latin1Set([]latin1.Column{{DB: "d", Table: "t", Column: "a"}})
	cols := []sqlvalue.Column{
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "latin1"},
		{Name: "b", TypeName: "VARCHAR", CharacterSet: "latin1"},
	}
	got := markLatin1(set, "d", "t", cols)
	if got[0].CharacterSet != "utf8mb4" || got[1].CharacterSet != "latin1" {
		t.Errorf("character sets = %q, %q; want utf8mb4, latin1", got[0].CharacterSet, got[1].CharacterSet)
	}

	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{"d": {
		{Name: "t", Columns: []mask.CatalogColumn{{Name: "a", CharacterSet: "latin1"}, {Name: "b", CharacterSet: "latin1"}}},
		{Name: "u", Columns: []mask.CatalogColumn{{Name: "a", CharacterSet: "latin1"}}},
	}}}
	utf8Catalog(cat, set)
	tt, u := cat.Databases["d"][0], cat.Databases["d"][1]
	if tt.Columns[0].CharacterSet != "utf8mb4" || tt.Columns[1].CharacterSet != "latin1" || u.Columns[0].CharacterSet != "latin1" {
		t.Errorf("catalog = %+v %+v; want only d.t.a changed", tt.Columns, u.Columns)
	}
}

func TestMarkLatin1AsUTF8(t *testing.T) {
	cols := []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "a", TypeName: "VARCHAR", CharacterSet: "latin1"},
		{Name: "b", TypeName: "VARCHAR", CharacterSet: "latin1"},
	}
	set := latin1Set([]latin1.Column{{DB: "d", Table: "t", Column: "a"}, {DB: "d", Table: "u", Column: "b"}})
	got := markLatin1(set, "d", "t", cols)
	if !got[1].Latin1AsUTF8 || got[0].Latin1AsUTF8 || got[2].Latin1AsUTF8 {
		t.Errorf("marked = %v %v %v, want only a", got[0].Latin1AsUTF8, got[1].Latin1AsUTF8, got[2].Latin1AsUTF8)
	}
	// The slice the catalog holds is not changed: it is shared by later reads.
	if cols[1].Latin1AsUTF8 {
		t.Error("markLatin1 changed its argument")
	}
	// Nothing to mark: the columns are returned as they are.
	if again := markLatin1(set, "d", "other", cols); &again[0] != &cols[0] {
		t.Error("a table without a marked column was copied")
	}
	if again := markLatin1(nil, "d", "t", cols); &again[0] != &cols[0] {
		t.Error("no columns at all: the columns were copied")
	}
}
