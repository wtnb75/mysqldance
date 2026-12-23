package dump

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
)

// CHECK constraints that convert are in the constraints file, are in
// pg_constraint after the restore, and are enforced there; the others are
// reported with the reason. MySQL 5.7, 5.6 and 5.5 parse a CHECK and keep nothing, so
// they have nothing to output.
func TestPostgresChecks(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	long := strings.Repeat("ck", 32) // 64 characters, the most MySQL takes
	e.exec(t,
		"CREATE TABLE ck ("+
			" id INT NOT NULL PRIMARY KEY,"+
			// A CHECK on a column and on the table come out the same way. It has no
			// name here: MariaDB takes no CONSTRAINT name on a column.
			" age INT NOT NULL CHECK (age >= 0),"+
			// Case-sensitive, so that the comparisons on it are output.
			" name VARCHAR(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,"+
			" price DECIMAL(10,2) NOT NULL,"+
			" flag TINYINT(1) NOT NULL,"+
			" CONSTRAINT ck_id CHECK (id BETWEEN 1 AND 1000),"+
			" CONSTRAINT ck_name CHECK (name <> 'bad'),"+
			// A quote and a backslash in a literal (MySQL escapes the clause once more).
			" CONSTRAINT ck_quote CHECK (name <> 'it''s' AND name <> 'a\\\\b'),"+
			" CONSTRAINT ck_price CHECK (price >= 0),"+
			" CONSTRAINT ck_len CHECK (char_length(name) > 0),"+
			// TINYINT(1) is boolean in PostgreSQL, which has no IN (0, 1) on it.
			" CONSTRAINT ck_flag CHECK (flag IN (0, 1)),"+
			" CONSTRAINT `"+long+"` CHECK (age < 1000))",
		"INSERT INTO ck VALUES (1, 20, 'ok', 5.00, 1), (2, 0, 'zero', 0.00, 0)",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	constraints := readFiles(t, dir)[naming.ConstraintsFile(db)]

	if e.isMySQL5(t) {
		if strings.Contains(constraints, "CHECK") || strings.Contains(log, "CHECK constraint") {
			t.Errorf("a server that keeps no CHECK has one in the output:\n%s\n%s", constraints, log)
		}
		return
	}
	for _, want := range []string{
		`ADD CONSTRAINT "ck_id" CHECK (`,
		`ADD CONSTRAINT "ck_name" CHECK (`,
		`ADD CONSTRAINT "ck_quote" CHECK (`,
		`ADD CONSTRAINT "ck_price" CHECK (`,
	} {
		if !strings.Contains(constraints, want) {
			t.Errorf("the constraints file lacks %q:\n%s", want, constraints)
		}
	}
	for _, name := range []string{"ck_len", "ck_flag"} {
		if strings.Contains(constraints, `"`+name+`"`) {
			t.Errorf("%s is in the constraints file, but it does not convert:\n%s", name, constraints)
		}
	}
	for _, want := range []string{
		"CHECK constraint `ck_len` is not output: CHAR_LENGTH() cannot be converted to PostgreSQL",
		"CHECK constraint `ck_flag` is not output: the boolean column `flag`",
		"CHECK constraint `" + long + "` is named",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	// The constraints are after the data: restoring runs the files in order.
	pg.restore(t, dir)
	conn := pg.connect(t)
	got := pgCells(t, conn, db, "SELECT conname::text FROM pg_constraint WHERE contype = 'c' AND connamespace = current_schema()::regnamespace ORDER BY 1")
	if len(got) != 6 {
		t.Errorf("CHECK constraints in PostgreSQL = %q, want 6 (the unnamed one of age, ck_id, ck_name, ck_quote, ck_price, and the long one)", got)
	}
	for _, want := range []string{`"ck_id"`, `"ck_name"`, `"ck_quote"`, `"ck_price"`} {
		if !slices.Contains(got, want) {
			t.Errorf("pg_constraint lacks %s: %q", want, got)
		}
	}
	rows := pgCells(t, conn, db, "SELECT id::text, age::text, name, price::text FROM ck ORDER BY id")
	wantRows := cells(t, adminQuery{e}, "SELECT id, age, name, price FROM `"+db+"`.ck ORDER BY id")
	if !reflect.DeepEqual(rows, wantRows) {
		t.Errorf("rows in PostgreSQL = %q, in MySQL = %q", rows, wantRows)
	}
	// Each row breaks one constraint that was output.
	for _, bad := range []string{
		"INSERT INTO ck VALUES (3, -1, 'x', 1.00, true)",
		"INSERT INTO ck VALUES (1001, 1, 'x', 1.00, true)",
		"INSERT INTO ck VALUES (3, 1, 'bad', 1.00, true)",
		"INSERT INTO ck VALUES (3, 1, 'it''s', 1.00, true)",
		`INSERT INTO ck VALUES (3, 1, 'a\b', 1.00, true)`,
		"INSERT INTO ck VALUES (3, 1, 'x', -1.00, true)",
		"INSERT INTO ck VALUES (3, 1000, 'x', 1.00, true)",
	} {
		// SQLSTATE 23514 is check_violation on both servers; the message differs
		// ("violates check constraint" on PostgreSQL, "failed to satisfy CHECK
		// constraint" on CockroachDB).
		_, err := conn.Exec(context.Background(), bad)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("%s: err = %v, want a CHECK constraint violation (SQLSTATE 23514)", bad, err)
		}
	}
	if _, err := conn.Exec(context.Background(), "INSERT INTO ck VALUES (3, 1, 'fine', 1.00, true)"); err != nil {
		t.Errorf("a row that satisfies the constraints: %v", err)
	}
}
