package dump

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// unassignedCharsets are a code each character set has no character for (design
// 11); the server converts it to "?" when it is read as utf8mb4.
var unassignedCharsets = []struct{ charset, unassigned string }{
	{"cp932", "8540"}, {"sjis", "8540"}, {"ujis", "A9A1"}, {"gbk", "FEFE"}, {"big5", "F9FE"},
}

// bytesOf returns "id=HEX" of every row of table, read as bytes, in id order
// (the column v is the one that may hold a lost code).
func (e *env) bytesOf(t *testing.T, table string) []string {
	t.Helper()
	rows, err := e.admin.QueryContext(context.Background(),
		"SELECT id, IFNULL(HEX(CAST(v AS BINARY)), 'NULL') FROM "+sqlvalue.QuoteIdent(table)+" ORDER BY id, 2")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id int
		var h string
		if err := rows.Scan(&id, &h); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d=%s", id, h))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestUnassignedCodesRoundTrip checks that a value with a code its character set
// has no character for comes back from a dump and restore with the same bytes,
// that the other rows are unchanged, and that the log names the table and column
// and counts the values without showing one (B-234).
func TestUnassignedCodesRoundTrip(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	for _, c := range unassignedCharsets {
		e.exec(t,
			fmt.Sprintf("CREATE TABLE k_%[1]s (id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET %[1]s)", c.charset),
			// A table without a key goes through the sort.
			fmt.Sprintf("CREATE TABLE n_%[1]s (id INT, v VARCHAR(20) CHARACTER SET %[1]s)", c.charset),
		)
		for _, tbl := range []string{"k_", "n_"} {
			e.exec(t, fmt.Sprintf("INSERT INTO %[1]s%[2]s VALUES"+
				" (1, _%[2]s X'%[3]s'), (2, _%[2]s X'61%[3]s62'), (3, _%[2]s X'3F'), (4, NULL), (5, _%[2]s X'61'), (6, _%[2]s X'')",
				tbl, c.charset, c.unassigned))
		}
	}
	var tables []string
	before := map[string][]string{}
	for _, c := range unassignedCharsets {
		for _, p := range []string{"k_", "n_"} {
			tables = append(tables, p+c.charset)
			before[p+c.charset] = e.bytesOf(t, p+c.charset)
		}
	}

	dir := t.TempDir()
	log := e.dump(t, dir, db)
	e.exec(t, "DROP DATABASE "+sqlvalue.QuoteIdent(db))
	e.restore(t, dir)
	e.exec(t, "USE "+sqlvalue.QuoteIdent(db))

	for _, tbl := range tables {
		if got := e.bytesOf(t, tbl); strings.Join(got, ",") != strings.Join(before[tbl], ",") {
			t.Errorf("%s: restored %v, want %v", tbl, got, before[tbl])
		}
	}
	for _, c := range unassignedCharsets {
		for _, p := range []string{"k_", "n_"} {
			found := false
			for line := range strings.SplitSeq(log, "\n") {
				if !strings.Contains(line, "column `v` has 2 values") {
					continue
				}
				if strings.HasPrefix(line, "level=INFO ") &&
					strings.Contains(line, " table="+p+c.charset) && strings.Contains(line, " database="+db) {
					found = true
				}
				if strings.Contains(strings.ToUpper(strings.SplitN(line, " database=", 2)[0]), c.unassigned) {
					t.Errorf("a log line carries a value: %s", line)
				}
			}
			if !found {
				t.Errorf("no INFO line for %s%s in:\n%s", p, c.charset, log)
			}
		}
	}
}
