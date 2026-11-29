package source

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// reorderPartsOf derives the key columns of ti the way mask.Plan.Reorder does for a
// catalog: the columns of OrderBy at their position, compared by their type.
// unsigned names the integer columns that are UNSIGNED.
func reorderPartsOf(t *testing.T, ti TableInfo, unsigned ...string) []mask.KeyPart {
	t.Helper()
	var parts []mask.KeyPart
	for i, name := range ti.OrderBy {
		pos := -1
		for j, c := range ti.Columns {
			if c.Name == name {
				pos = j
			}
		}
		if pos < 0 {
			t.Fatalf("key column %s is not in the rows", name)
		}
		kind := mask.KeyKindOf(ti.OrderByTypes[i])
		if kind == mask.KeyOther {
			t.Fatalf("key column %s has the type %s", name, ti.OrderByTypes[i])
		}
		parts = append(parts, mask.KeyPart{Column: name, Position: pos, Kind: kind, Unsigned: slices.Contains(unsigned, name)})
	}
	return parts
}

// The key the dump sorts a transformed key by gives the order the server gives the
// same rows by ORDER BY (B-171): binary for a string, numeric for an integer (an
// UNSIGNED one above 2^63 included), column by column for a key of several. The
// rows are inserted in no order, and the second read asks the server for no order
// at all.
func TestReorderKeyMatchesTheServerOrder(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE ks (k VARCHAR(40) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL, v INT, PRIMARY KEY (k))",
		"INSERT INTO ks VALUES ('b',1),('A',2),('é',3),('ab',4),('B',5),('a',6),('あ',7),('aB',8),('Z0',9),('z',10),('e',11),('🙂',12),('',13),('a-',14),('a_',15)",
		"CREATE TABLE ki (a BIGINT NOT NULL, b VARCHAR(10) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL, PRIMARY KEY (a, b))",
		"INSERT INTO ki VALUES (10,'x'),(-1,'y'),(9000000000000000000,'x'),(0,'y'),(-9000000000000000000,'y'),(1,'x'),(-1,'x'),(10,'')",
		"CREATE TABLE ku (u BIGINT UNSIGNED NOT NULL, PRIMARY KEY (u))",
		"INSERT INTO ku VALUES (18446744073709551615),(1),(9223372036854775808),(0),(9223372036854775807),(10)",
		"CREATE TABLE km (s VARCHAR(10) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL, n INT NOT NULL, PRIMARY KEY (s, n))",
		"INSERT INTO km VALUES ('ab',0),('a',2),('a',-1),('b',-5),('ab',-1),('a',10)",
		"CREATE TABLE kt (n TINYINT NOT NULL, m MEDIUMINT UNSIGNED NOT NULL, PRIMARY KEY (n, m))",
		"INSERT INTO kt VALUES (127,16777215),(-128,0),(0,5),(-1,16777215),(-1,0)",
	)
	s := openSnapshot(t, cfg, db)
	ctx := context.Background()
	for _, c := range []struct {
		table    string
		unsigned []string
		first    string // the first row in the server's order, so the test is not about an empty or unordered table
	}{
		{"ks", nil, "''"},
		{"ki", nil, "-9000000000000000000"},
		{"ku", []string{"u"}, "0"},
		{"km", nil, "'a'"},
		{"kt", []string{"m"}, "-128"},
	} {
		t.Run(c.table, func(t *testing.T) {
			ti := tableByName(t, s, c.table)
			if len(ti.OrderBy) == 0 {
				t.Fatal("no key")
			}
			server, err := s.Rows(ctx, ti)
			if err != nil {
				t.Fatal(err)
			}
			if got := sqlvalue.Literals(server[0])[0]; got != c.first {
				t.Fatalf("the server's first row starts with %s, want %s", got, c.first)
			}
			sorted := ti
			sorted.Reorder = reorderPartsOf(t, ti, c.unsigned...)
			if q, err := s.rowsQuery(sorted); err != nil || strings.Contains(q, "ORDER BY") {
				t.Fatalf("query = %q, %v", q, err)
			}
			ours, err := s.Rows(ctx, sorted)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(literalsOf(server), literalsOf(ours)) {
				t.Errorf("the order differs\nserver: %v\nours:   %v", literalsOf(server), literalsOf(ours))
			}
		})
	}
}

func literalsOf(rows [][]sqlvalue.Value) [][]string {
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = sqlvalue.Literals(r)
	}
	return out
}
