package dump

import (
	"strings"
	"testing"

	"mysqldance/internal/naming"
	"mysqldance/internal/sqlvalue"
)

// A trigger, a procedure and an event whose body ends in a line comment are
// created through the driver (the mysql client may strip comments). The dump
// writes the delimiter on the next line so that the restore does not read it as
// part of the comment, and a second dump of the restored database is the same
// (B-265).
func TestLineCommentEndRestores(t *testing.T) {
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "this fixture")
	db := uniqueName(t)
	q := sqlvalue.QuoteIdent(db)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE items (id INT PRIMARY KEY, note VARCHAR(40))",
		"CREATE TRIGGER items_bi BEFORE INSERT ON items FOR EACH ROW SET NEW.note = 'trg' -- tail",
		"CREATE PROCEDURE lc_p() SELECT 'proc' # tail",
		"CREATE EVENT lc_e ON SCHEDULE EVERY 1 YEAR DISABLE DO SET @a = 1 -- tail",
	)

	dir := t.TempDir()
	e.dump(t, dir, db)
	files := readFiles(t, dir)
	for file, tail := range map[string]string{
		naming.TriggersFile(db): "-- tail\n",
		naming.RoutinesFile(db): "# tail\n",
		naming.EventsFile(db):   "-- tail\n",
	} {
		text := files[file]
		if !strings.Contains(text, tail) {
			t.Errorf("%s: no body ends with %q:\n%s", file, tail, text)
		}
		for line := range strings.SplitSeq(text, "\n") {
			if (strings.Contains(line, "tail")) && strings.HasSuffix(line, "$$") {
				t.Errorf("%s: delimiter is on the comment line %q", file, line)
			}
		}
	}

	e.exec(t, "DROP DATABASE "+q)
	e.restore(t, dir)
	e.exec(t, "USE "+q, "INSERT INTO items (id) VALUES (1)")
	if got := e.hexOf(t, "SELECT note FROM "+q+".items WHERE id = 1"); got != "trg" {
		t.Errorf("note after restore = %q, want trg", got)
	}
	if got := e.hexOf(t, "CALL "+q+".lc_p()"); got != "proc" {
		t.Errorf("CALL after restore = %q, want proc", got)
	}

	dir2 := t.TempDir()
	e.dump(t, dir2, db)
	files2 := readFiles(t, dir2)
	for _, file := range []string{naming.TriggersFile(db), naming.RoutinesFile(db), naming.EventsFile(db)} {
		if files2[file] != files[file] {
			t.Errorf("%s: second dump differs\nfirst:  %q\nsecond: %q", file, files[file], files2[file])
		}
	}
}
