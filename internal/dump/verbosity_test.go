package dump

import (
	"context"
	"strconv"
	"testing"

	"mysqldance/internal/naming"
)

// TestGlobalVerbosityDoesNotChangeSchema dumps the same database with the
// global show_create_table_verbosity at OFF and at ON and requires byte-equal
// schema files: the session pins the variable, on 5.7.22 and later too (B-141).
// Servers without the variable (MariaDB, 5.7.21 and earlier, 5.6) skip it.
func TestGlobalVerbosityDoesNotChangeSchema(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var orig int
	if err := e.admin.QueryRowContext(ctx, "SELECT @@GLOBAL.show_create_table_verbosity + 0").Scan(&orig); err != nil {
		t.Skipf("the server has no show_create_table_verbosity: %v", err)
	}
	// The variable is global to the server: put back what the test found (read
	// as a number, which is how every server that has it accepts it back).
	t.Cleanup(func() {
		if _, err := e.admin.ExecContext(context.Background(), "SET GLOBAL show_create_table_verbosity = "+strconv.Itoa(orig)); err != nil {
			t.Errorf("restore the global show_create_table_verbosity: %v", err)
		}
	})

	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, a VARCHAR(10))", "INSERT INTO t VALUES (1, 'x')")

	schemas := map[string]string{}
	for _, v := range []string{"0", "1"} {
		e.exec(t, "SET GLOBAL show_create_table_verbosity = "+v)
		dir := t.TempDir()
		e.dump(t, dir, db)
		schemas[v] = readFiles(t, dir)[naming.SchemaFile(db)]
	}
	if schemas["0"] == "" || schemas["0"] != schemas["1"] {
		t.Errorf("the schema file changes with the global show_create_table_verbosity\nOFF:\n%s\nON:\n%s", schemas["0"], schemas["1"])
	}
}
