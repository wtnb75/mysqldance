package dump

import (
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
)

// checkCompareFixture creates a table whose rows pass the CHECK constraints in
// MySQL only because of how MySQL compares: without regard to case in a _ci
// column, and by index or bits for an ENUM or SET next to a number.
func checkCompareFixture(t *testing.T, e *env) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE cc ("+
			" id INT NOT NULL PRIMARY KEY,"+
			" code VARCHAR(10) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci NOT NULL,"+
			" kind ENUM('low','high') CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,"+
			" tags SET('p','q') CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,"+
			" CONSTRAINT ck_in CHECK (code IN ('A','B')),"+
			" CONSTRAINT ck_eq CHECK (code = 'A' OR id > 1),"+
			" CONSTRAINT ck_ne CHECK (NOT (code <> 'A') OR id > 1),"+
			" CONSTRAINT ck_enum CHECK (kind > 0),"+
			" CONSTRAINT ck_set CHECK (tags IN (1,2,3)),"+
			// These agree with the targets and are kept.
			" CONSTRAINT ck_label CHECK (kind IN ('low','high')),"+
			" CONSTRAINT ck_num CHECK (code IS NOT NULL AND id > 0))",
		"INSERT INTO cc VALUES (1, 'a', 'low', 'p'), (2, 'b', 'high', 'p,q')",
	)
	return db
}

var (
	checkCompareKept    = []string{"ck_label", "ck_num"}
	checkCompareDropped = map[string]string{
		"ck_in":   "whose collation is case-insensitive",
		"ck_eq":   "whose collation is case-insensitive",
		"ck_ne":   "whose collation is case-insensitive",
		"ck_enum": "with a number",
		"ck_set":  "with a number",
	}
)

// assertCheckCompare checks the output and the warnings. MySQL 5.7, 5.6 and 5.5
// keep no CHECK, so there is none to judge there.
func assertCheckCompare(t *testing.T, e *env, output, log string) {
	t.Helper()
	if e.isMySQL5(t) {
		return
	}
	for _, name := range checkCompareKept {
		if !strings.Contains(output, name) {
			t.Errorf("%s is not in the output:\n%s", name, output)
		}
	}
	for name, reason := range checkCompareDropped {
		if strings.Contains(output, name) {
			t.Errorf("%s is in the output:\n%s", name, output)
		}
		_, after, found := strings.Cut(log, "CHECK constraint `"+name+"` is not output: ")
		line, _, _ := strings.Cut(after, "\n")
		if !found || !strings.Contains(line, reason) {
			t.Errorf("no warning that %s is not output because %q:\n%s", name, reason, log)
		}
	}
}

func TestSQLiteRestoresRowsThatPassChecksOnlyInMySQL(t *testing.T) {
	e := newEnv(t)
	db := checkCompareFixture(t, e)
	dir := t.TempDir()
	log := e.dumpSQLite(t, dir, datafile.Options{}, db)
	assertCheckCompare(t, e, readFiles(t, dir)[naming.SchemaFile(db)], log)

	lite := restoreSQLite(t, dir)
	want := cells(t, adminQuery{e}, "SELECT id, code, kind, tags FROM `"+db+"`.cc ORDER BY id")
	if got := cells(t, lite, "SELECT id, code, kind, tags FROM cc ORDER BY id"); !reflect.DeepEqual(got, want) {
		t.Errorf("rows in SQLite = %q, in MySQL = %q", got, want)
	}
}

func TestPostgresRestoresRowsThatPassChecksOnlyInMySQL(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := checkCompareFixture(t, e)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	assertCheckCompare(t, e, readFiles(t, dir)[naming.ConstraintsFile(db)], log)

	pg.restore(t, dir)
	rows := pgCells(t, pg.connect(t), db, "SELECT id::text, code, kind, tags FROM cc ORDER BY id")
	want := cells(t, adminQuery{e}, "SELECT id, code, kind, tags FROM `"+db+"`.cc ORDER BY id")
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows in PostgreSQL = %q, in MySQL = %q", rows, want)
	}
}
