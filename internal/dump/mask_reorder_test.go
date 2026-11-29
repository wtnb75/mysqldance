package dump

import (
	"context"
	"io"
	"reflect"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// seenTable is a row source that records the table the reader is asked to read.
type seenTable struct{ got *source.TableInfo }

func (s seenTable) EachRow(_ context.Context, t source.TableInfo, _ func([]sqlvalue.Value) error) error {
	*s.got = t
	return nil
}

// A transform on the ordering key tells the reader to sort the rows by the new
// key and to compare them on it (B-171); a table whose key is left alone is read
// as it was.
func TestWriteTablePassesTheReorderOfAMaskedKey(t *testing.T) {
	reg := mask.DefaultRegistry()
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{"d": {{
		Name: "t",
		Columns: []mask.CatalogColumn{
			{Name: "id", TypeName: "VARCHAR", ColumnType: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4"},
			{Name: "note", TypeName: "VARCHAR", ColumnType: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4", Nullable: true},
		},
		OrderBy: []string{"id"},
		Indexes: []mask.CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
	}}}}
	cols := []sqlvalue.Column{{Name: "id", TypeName: "VARCHAR"}, {Name: "note", TypeName: "VARCHAR"}}
	for _, c := range []struct {
		column     string
		wantKey    []mask.KeyPart
		wantUnique int
	}{
		{"id", []mask.KeyPart{{Column: "id", Position: 0, Kind: mask.KeyString}}, 1},
		{"note", nil, 0},
	} {
		t.Run(c.column, func(t *testing.T) {
			rules, err := mask.Parse([]byte("version: 1\nrules:\n  d.t."+c.column+":\n    use: hash_keep_shape\n"), reg)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := rules.Resolve(cat, reg, &salt)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			opt := Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewMySQL(datafile.Options{}), maskPlan: plan}
			info := source.TableInfo{
				Name: "t", Columns: cols, OrderBy: []string{"id"}, OrderByTypes: []string{"varchar"},
				Def: &source.TableDef{Columns: []source.ColumnDef{
					{Name: "id", Type: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_bin"},
					{Name: "note", Type: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_bin"},
				}},
			}
			var seen source.TableInfo
			st := &stage{dir: dir}
			if _, err := writeTable(context.Background(), opt, seenTable{&seen}, naming.NewPlan("d", []string{"t"}), "d", info, st); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(seen.Reorder, c.wantKey) {
				t.Errorf("Reorder = %+v, want %+v", seen.Reorder, c.wantKey)
			}
			if len(seen.Unique) != c.wantUnique {
				t.Errorf("Unique = %+v, want %d checks", seen.Unique, c.wantUnique)
			}
		})
	}
}
