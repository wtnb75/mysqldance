package source

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

// TestTableInfoCharacterSets checks that Tables reports the character set of each
// column from the catalog, "" for a column that has none.
func TestTableInfoCharacterSets(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE cs (id INT PRIMARY KEY, a VARCHAR(5) CHARACTER SET cp932,"+
		" b VARCHAR(5) CHARACTER SET latin1, c TEXT CHARACTER SET utf8mb4, d VARBINARY(5), e DATETIME)")
	s := openSnapshot(t, cfg, db)
	got := map[string]string{}
	for _, c := range tableByName(t, s, "cs").Columns {
		got[c.Name] = c.CharacterSet
	}
	want := map[string]string{"id": "", "a": "cp932", "b": "latin1", "c": "utf8mb4", "d": "", "e": ""}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("column %s: CharacterSet = %q, want %q", k, got[k], v)
		}
	}
}

// unassignedCase is a character set and codes of it found in section 11 of the
// design document: one the character set does not assign (it reads as "?") and one
// it does (the hiragana A, or another character that makes the trip to utf8mb4).
type unassignedCase struct {
	charset, unassigned, assigned, assignedText string
}

var unassignedCases = []unassignedCase{
	{"cp932", "8540", "82A0", "あ"},
	{"sjis", "8540", "82A0", "あ"},
	{"ujis", "A9A1", "A4A2", "あ"},
	{"gbk", "FEFE", "B0A1", "啊"},
	{"big5", "F9FE", "A440", "一"},
}

// TestUnassignedCodesAreReadAsOriginalBytes checks, on a server, that a value
// utf8mb4 cannot give back gets its original bytes and the value stays what the
// server converted ("?"), that no other value gets them (an assigned code, a real
// "?", NULL), and that a column of another character set is read as before
// (B-233).
func TestUnassignedCodesAreReadAsOriginalBytes(t *testing.T) {
	cfg, db, conn := testDB(t)
	for _, c := range unassignedCases {
		mustExec(t, conn,
			fmt.Sprintf("CREATE TABLE t_%[1]s (id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET %[1]s,"+
				" x TEXT CHARACTER SET %[1]s, l VARCHAR(20) CHARACTER SET latin1, u VARCHAR(20) CHARACTER SET utf8mb4)", c.charset),
			fmt.Sprintf("INSERT INTO t_%[1]s VALUES"+
				" (1, _%[1]s X'%[2]s', _%[1]s X'%[2]s', 'l1', 'u1'),"+
				" (2, _%[1]s X'%[3]s', _%[1]s X'%[3]s', 'l2', 'u2'),"+
				" (3, _%[1]s X'3F', _%[1]s X'3F', 'l3', 'u3'),"+
				" (4, NULL, NULL, NULL, NULL),"+
				" (5, _%[1]s X'61%[2]s62', _%[1]s X'61%[2]s62', 'l5', 'u5'),"+
				" (6, _%[1]s X'', _%[1]s X'', '', ''),"+
				// Trailing spaces: the _bin collation of the check pads with them, so they
				// must not make a lost value look equal (and must not make 'a ' lossy).
				" (7, _%[1]s X'%[2]s20', _%[1]s X'%[2]s20', 'l7', 'u7'),"+
				" (8, _%[1]s X'6120', _%[1]s X'6120', 'l8', 'u8')", c.charset, c.unassigned, c.assigned),
		)
	}
	s := openSnapshot(t, cfg, db)
	for _, c := range unassignedCases {
		t.Run(c.charset, func(t *testing.T) {
			ti := tableByName(t, s, "t_"+c.charset)
			rows, err := s.Rows(context.Background(), ti)
			if err != nil {
				t.Fatal(err)
			}
			// column index: 0 id, 1 v, 2 x, 3 l, 4 u. A "" original is none.
			want := []struct{ literal, original string }{
				{"'?'", c.unassigned},
				{"'" + c.assignedText + "'", ""},
				{"'?'", ""}, // a real "?": utf8mb4 gives it back
				{"NULL", ""},
				{"'a?b'", "61" + c.unassigned + "62"},
				{"''", ""},
				{"'? '", c.unassigned + "20"},
				{"'a '", ""},
			}
			if len(rows) != len(want) {
				t.Fatalf("%d rows, want %d", len(rows), len(want))
			}
			for i, w := range want {
				for _, col := range []int{1, 2} {
					v := rows[i][col]
					if got := v.Literal(); got != w.literal {
						t.Errorf("row %d column %s: literal %s, want %s", i+1, ti.Columns[col].Name, got, w.literal)
					}
					orig, cs, ok := v.Original()
					if w.original == "" {
						if ok {
							t.Errorf("row %d column %s: has the original bytes %x", i+1, ti.Columns[col].Name, orig)
						}
						continue
					}
					if !ok || cs != c.charset || strings.ToUpper(hex.EncodeToString(orig)) != w.original {
						t.Errorf("row %d column %s: Original() = %x, %q, %v; want %s, %s",
							i+1, ti.Columns[col].Name, orig, cs, ok, w.original, c.charset)
					}
				}
				// The columns of other character sets are never given any.
				for _, col := range []int{0, 3, 4} {
					if _, _, ok := rows[i][col].Original(); ok {
						t.Errorf("row %d column %s: has original bytes", i+1, ti.Columns[col].Name)
					}
				}
			}
			if len(rows[0]) != 5 {
				t.Errorf("a row has %d values, want 5 (the check is not a column)", len(rows[0]))
			}
		})
	}
}

// A table without a key is sorted by the text of its rows; the original bytes
// must come back from the sort, and the sort order must not depend on them.
func TestUnassignedCodesThroughTheSort(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE nokey (v VARCHAR(20) CHARACTER SET cp932, n INT)",
		"INSERT INTO nokey VALUES (_cp932 X'8540', 2), (_cp932 X'82A0', 1), (_cp932 X'8540', 3)",
	)
	s := openSnapshot(t, cfg, db)
	rows, err := s.Rows(context.Background(), tableByName(t, s, "nokey"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		o, _, ok := r[0].Original()
		lits := make([]string, len(r))
		for i, v := range r {
			lits[i] = v.Literal() // the value as read; the sort key is made of it
		}
		got = append(got, strings.Join(lits, ",")+fmt.Sprintf(" %x %v", o, ok))
	}
	want := []string{"'?',2 8540 true", "'?',3 8540 true", "'あ',1  false"}
	if strings.Join(got, ";") != strings.Join(want, ";") {
		t.Errorf("rows = %q, want %q", got, want)
	}
}
