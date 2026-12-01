package writer

import (
	"strings"
	"testing"

	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// pgCheckDef is a table that has a boolean column (TINYINT(1)), integers, text,
// a DECIMAL, a binary column and a generated column.
func pgCheckDef() source.TableDef {
	return source.TableDef{Columns: []source.ColumnDef{
		{Name: "id", Type: "int", DataType: "int"},
		{Name: "flag", Type: "tinyint(1)", DataType: "tinyint"},
		{Name: "small", Type: "tinyint(4)", DataType: "tinyint"},
		{Name: "qty", Type: "decimal(10,2)", DataType: "decimal"},
		{Name: "code", Type: "varchar(10)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_bin"},
		{Name: "ci", Type: "varchar(10)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_0900_ai_ci"},
		{Name: "tok", Type: "varbinary(16)", DataType: "varbinary"},
		{Name: "gen", Type: "int", DataType: "int", Generated: true},
	}}
}

func TestConvertPostgresCheck(t *testing.T) {
	cases := []struct {
		name, clause, want string
		caution            []string
	}{
		{"MySQL form", "(`id` > 0)", `"id" > 0`, nil},
		{"MariaDB form", "`id` > 0", `"id" > 0`, nil},
		{"a DECIMAL column", "(`qty` >= 0)", `"qty" >= 0`, nil},
		{"a boolean column used as a condition", "((`flag` is not null) or (`id` > 0))", `("flag" is not null) or ("id" > 0)`, nil},
		{"an integer column that is not boolean", "(`small` in (0,1))", `"small" in (0,1)`, nil},
		{"a string", "(`code` <> _utf8mb4'bad')", `"code" <> 'bad'`, []string{"a string literal"}},
		{"a case-insensitive column compared", "(`ci` <> _utf8mb4'x')", `"ci" <> 'x'`,
			[]string{"a string literal", cautionCaseTextPG}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cols, env := pgCheckContext(pgCheckDef())
			got, caution, reason := convertCheck(pgDialect, env, c.clause, cols)
			if reason != "" {
				t.Fatalf("not converted: %s", reason)
			}
			if got != c.want {
				t.Errorf("expression = %q, want %q", got, c.want)
			}
			if strings.Join(caution, "|") != strings.Join(c.caution, "|") {
				t.Errorf("caution = %q, want %q", caution, c.caution)
			}
		})
	}
}

func TestConvertPostgresCheckRefused(t *testing.T) {
	cases := []struct{ name, clause, reason string }{
		// TINYINT(1) is boolean in PostgreSQL, which has no arithmetic or number
		// comparison on boolean (the same judgment as for a view).
		{"a boolean column compared with a number", "(`flag` > 0)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in a comparison with a number"},
		{"a boolean column in a list of numbers", "(`flag` in (0,1))", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in a list or range of numbers"},
		{"a number compared with a boolean column", "(1 = `flag`)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in a comparison with a number"},
		{"a boolean column in arithmetic", "((`flag` + `id`) > 1)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in arithmetic"},
		{"a boolean column as a function argument", "(abs(`flag`) > 0)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used as an argument of ABS()"},
		{"a boolean column compared with a signed number", "(`flag` <> -1)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in a comparison with a number"},
		{"a boolean column compared with an integer column", "(`flag` <= `id`)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in a comparison with the column `id`, which is not boolean"},
		{"an integer column compared with a boolean column", "(`id` = `flag`)", "the boolean column `flag` (TINYINT(1) becomes boolean) is used in a comparison with the column `id`, which is not boolean"},
		// MariaDB keeps the case of the clause as typed; column names do not depend on case.
		{"a boolean column spelled in another case", "(`FLAG` in (0,1))", "the boolean column `FLAG` (TINYINT(1) becomes boolean) is used in a list or range of numbers"},
		// TRUE and FALSE are boolean in PostgreSQL, and nothing here knows the type of
		// the other operand (`qty <> false` is "integer <> boolean" there).
		{"TRUE", "(`id` <> true)", "TRUE cannot be converted to PostgreSQL"},
		{"FALSE", "(`id` <> false)", "FALSE cannot be converted to PostgreSQL"},
		{"a generated column", "(`gen` > 0)", "the column `gen`, which is not output"},
		{"a binary column", "(`tok` <> _utf8mb4'')", "the column `tok`, which PostgreSQL holds as bytea"},
		{"a function that is not allowed", "(char_length(`code`) > 1)", "CHAR_LENGTH() cannot be converted to PostgreSQL"},
		{"a qualified column", "(`t`.`id` > 0)", "a qualified column name"},
		{"a column name over the limit", "(`" + strings.Repeat("c", 64) + "` > 0)", "which is not output"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cols, env := pgCheckContext(pgCheckDef())
			got, _, reason := convertCheck(pgDialect, env, c.clause, cols)
			if reason == "" {
				t.Fatalf("converted to %q, want it refused with %q", got, c.reason)
			}
			if !strings.Contains(reason, c.reason) {
				t.Errorf("reason = %q, want it to contain %q", reason, c.reason)
			}
		})
	}
}

// The CHECK constraints go to the constraints file, after the foreign keys of the
// table, in the order of the table's list. A constraint that cannot be carried
// over is said once, with the reason; the schema file no longer mentions it.
func TestPostgresConstraintsHaveChecks(t *testing.T) {
	got, warns, err := writeConstraintsText(t, pgSchema())
	if err != nil {
		t.Fatal(err)
	}
	want := wantSettings + "SET search_path = \"d\";\n" +
		"ALTER TABLE \"child\" ADD CONSTRAINT \"fk_parent\" FOREIGN KEY (\"parent_id\", \"code\") " +
		"REFERENCES \"parent\" (\"id\", \"code\") ON DELETE CASCADE ON UPDATE RESTRICT;\n" +
		"ALTER TABLE \"child\" ADD CONSTRAINT \"ck_code\" CHECK (\"code\" <> 'bad');\n" +
		"ALTER TABLE \"child\" ADD CONSTRAINT \"ck_id\" CHECK (\"id\" > 0);\n" +
		"ALTER TABLE \"child\" ADD CONSTRAINT \"ck_qty\" CHECK (\"qty\" >= 0);\n"
	if got != want {
		t.Errorf("constraints differ\n got:\n%s\nwant:\n%s", got, want)
	}
	for _, w := range []string{
		"table `child`: CHECK constraint `ck_off` is not output: it is NOT ENFORCED",
		"table `child`: CHECK constraint `ck_twice` is not output: it uses the column `twice`, which is not output",
		"table `child`: CHECK constraint `ck_when` is not output: NOW() cannot be converted to PostgreSQL",
		"table `child`: CHECK constraint `ck_code` is output, but its result may differ from MySQL: a string literal (",
	} {
		if !containsAny(warns, w) {
			t.Errorf("no warning contains %q; got %q", w, warns)
		}
	}
	for _, w := range warns {
		if strings.Contains(w, "CHECK constraint `ck_id`") || strings.Contains(w, "CHECK constraint `ck_qty`") {
			t.Errorf("a constraint that is output has a warning: %q", w)
		}
	}
	// Said once: the schema file does not repeat it.
	_, schemaWarns := writeSchemaText(t, pgSchema())
	if containsAny(schemaWarns, "CHECK constraint") {
		t.Errorf("WriteSchema warns about a CHECK constraint: %q", schemaWarns)
	}
}

// A database whose only constraints are CHECKs still gets them in its file.
func TestPostgresConstraintsOfCheckOnlyDatabase(t *testing.T) {
	s := typesSchema()
	for name, def := range s.Defs {
		def.Checks = []source.CheckDef{{Name: "ck_pos", Clause: "(`id` > 0)", Enforced: true}}
		s.Defs[name] = def
		break
	}
	got, _, err := writeConstraintsText(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `ADD CONSTRAINT "ck_pos" CHECK ("id" > 0);`) {
		t.Errorf("the CHECK constraint is not in:\n%s", got)
	}
}

func checkSchema(names ...string) Schema {
	s := pgSchema()
	d := s.Defs["child"]
	d.ForeignKeys = nil
	d.Checks = nil
	for _, n := range names {
		d.Checks = append(d.Checks, source.CheckDef{Name: n, Clause: "(`id` > 0)", Enforced: true})
	}
	s.Defs["child"] = d
	return s
}

// MySQL takes 64 characters in a name, PostgreSQL 63 bytes: the rule of the
// foreign keys (pgShortName) applies, and the warning names both.
func TestPostgresShortensLongCheckName(t *testing.T) {
	long := strings.Repeat("k", 64)
	got, warns, err := writeConstraintsText(t, checkSchema(long))
	if err != nil {
		t.Fatal(err)
	}
	if want := `ADD CONSTRAINT ` + sqlvalue.QuotePGIdent(pgShortName(long)) + ` CHECK (`; !strings.Contains(got, want) {
		t.Errorf("no %q in:\n%s", want, got)
	}
	if !containsAny(warns, "CHECK constraint `"+long+"` is named `"+pgShortName(long)+"` in PostgreSQL") {
		t.Errorf("no warning about the shortened name: %q", warns)
	}
}

// Two names that are one after the cut, or a name that is the primary key's, are
// an error that names the full name (a failed run prints no warnings).
func TestPostgresCheckNameCollisionIsAnError(t *testing.T) {
	long := strings.Repeat("k", 64)
	for name, s := range map[string]Schema{
		"shortened twice":     checkSchema(long, pgShortName(long)),
		"the primary key":     checkSchema("child__PRIMARY"),
		"the same name twice": checkSchema("ck", "ck"),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := writeConstraintsText(t, s)
			if err == nil {
				t.Fatal("WriteConstraints succeeded")
			}
		})
	}
	_, _, err := writeConstraintsText(t, checkSchema(long, pgShortName(long)))
	if err == nil || !strings.Contains(err.Error(), long) {
		t.Errorf("the error does not name the full name: %v", err)
	}
}

// A CHECK constraint of a table is in the file of its own database only, however
// the foreign keys between databases are placed.
func TestPostgresChecksStayInTheirOwnDatabase(t *testing.T) {
	a, b := pgCheckPeers()
	for _, c := range []struct {
		host, other Schema
		want, not   string
	}{{a, b, "ck_a", "ck_b"}, {b, a, "ck_b", "ck_a"}} {
		c.host.Peers = []Schema{c.other}
		got, _, err := writeConstraintsText(t, c.host)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, `"`+c.want+`"`) || strings.Contains(got, `"`+c.not+`"`) {
			t.Errorf("file of %s:\n%s", c.host.DB, got)
		}
	}
}

func pgCheckPeers() (Schema, Schema) {
	mk := func(db, ck string) Schema {
		return Schema{
			DB:              db,
			ConstraintsFile: db + ".90-constraints.sql",
			Tables:          []source.TableInfo{{Name: "t"}},
			Defs: map[string]source.TableDef{"t": {
				Columns: []source.ColumnDef{{Name: "id", Type: "int", DataType: "int"}},
				Checks:  []source.CheckDef{{Name: ck, Clause: "(`id` > 0)", Enforced: true}},
			}},
		}
	}
	return mk("a", "ck_a"), mk("b", "ck_b")
}
