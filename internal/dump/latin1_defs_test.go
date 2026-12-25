package dump

import (
	"testing"

	"mysqldance/internal/latin1"
	"mysqldance/internal/source"
)

// The definitions a writer gets say utf8mb4 for the columns of --latin1-as,
// and the slices they came from are not changed.
func TestUTF8Defs(t *testing.T) {
	cols := []source.ColumnDef{{Name: "a", CharacterSet: "latin1"}, {Name: "b", CharacterSet: "latin1"}}
	defs := map[string]source.TableDef{"t": {Columns: cols}, "u": {Columns: cols}}
	utf8Defs(defs, map[latin1.Column]latin1.Encoding{{DB: "d", Table: "t", Column: "b"}: latin1.UTF8}, "d")

	for _, tc := range []struct {
		name, got, want string
	}{
		{"t.a", defs["t"].Columns[0].CharacterSet, "latin1"},
		{"t.b", defs["t"].Columns[1].CharacterSet, "utf8mb4"},
		{"u.b", defs["u"].Columns[1].CharacterSet, "latin1"},
		{"source t.b", cols[1].CharacterSet, "latin1"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: character set = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
