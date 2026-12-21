package dump

import (
	"context"
	"strings"
	"testing"

	"mysqldance/internal/naming"
	"mysqldance/internal/sqlvalue"
)

// hexOf runs query on the test server and returns the single string it selects.
func (e *env) hexOf(t *testing.T, query string) string {
	t.Helper()
	var s string
	if err := e.admin.QueryRowContext(context.Background(), query).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

// A trigger with a NUL byte in a string comes back from SHOW CREATE TRIGGER with
// the raw byte on every server. The dump writes it as \0 so that the restore
// does not stop at "ASCII '\0' appeared in the statement", and the restored
// trigger returns the same bytes (B-264).
func TestTriggerWithNULByteRestores(t *testing.T) {
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "this fixture")
	db := uniqueName(t)
	q := sqlvalue.QuoteIdent(db)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE items (id INT PRIMARY KEY, note VARCHAR(40))",
		// A raw NUL in the statement; \\ + NUL is a backslash and a NUL.
		"CREATE TRIGGER items_bi BEFORE INSERT ON items FOR EACH ROW SET NEW.note = CONCAT('a\x00b', '\\\\\x00c')",
	)
	e.exec(t, "INSERT INTO items (id) VALUES (1)")
	want := e.hexOf(t, "SELECT HEX(note) FROM "+q+".items WHERE id = 1")
	if want != "6100625C0063" {
		t.Fatalf("fixture value = %s, want 6100625C0063", want)
	}

	dir := t.TempDir()
	e.dump(t, dir, db)
	text := readFiles(t, dir)[naming.TriggersFile(db)]
	if strings.ContainsRune(text, 0) {
		t.Errorf("triggers file holds a NUL byte:\n%q", text)
	}
	if !strings.Contains(text, `'a\0b'`) {
		t.Errorf("triggers file does not hold the escaped string:\n%s", text)
	}

	e.exec(t, "DROP DATABASE "+q)
	e.restore(t, dir)
	e.exec(t, "USE "+q, "INSERT INTO items (id) VALUES (2)")
	if got := e.hexOf(t, "SELECT HEX(note) FROM "+q+".items WHERE id = 2"); got != want {
		t.Errorf("HEX(note) after restore = %s, want %s", got, want)
	}

	// Dumping the restored database gives the same file.
	dir2 := t.TempDir()
	e.dump(t, dir2, db)
	if got := readFiles(t, dir2)[naming.TriggersFile(db)]; got != text {
		t.Errorf("second dump differs\nfirst:  %q\nsecond: %q", text, got)
	}
}

// MariaDB returns the raw NUL of a stored procedure as well (MySQL 8.4 cuts the
// statement at the NUL, which the quote check refuses, and 5.7 fails SHOW
// CREATE PROCEDURE).
func TestProcedureWithNULByteRestoresOnMariaDB(t *testing.T) {
	e := newEnv(t)
	e.requireMariaDB(t)
	db := uniqueName(t)
	q := sqlvalue.QuoteIdent(db)
	e.createDB(t, db)
	e.exec(t, "CREATE PROCEDURE nul_p() SELECT HEX(CONCAT('a\x00b', '\\\\\x00c'))")
	call := func() string {
		return e.hexOf(t, "CALL "+q+".nul_p()")
	}
	want := call()
	if want != "6100625C0063" {
		t.Fatalf("fixture value = %s, want 6100625C0063", want)
	}

	dir := t.TempDir()
	e.dump(t, dir, db)
	text := readFiles(t, dir)[naming.RoutinesFile(db)]
	if strings.ContainsRune(text, 0) {
		t.Errorf("routines file holds a NUL byte:\n%q", text)
	}

	e.exec(t, "DROP DATABASE "+q)
	e.restore(t, dir)
	if got := call(); got != want {
		t.Errorf("CALL after restore = %s, want %s", got, want)
	}
}
