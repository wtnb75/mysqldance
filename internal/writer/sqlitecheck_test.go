package writer

import (
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/source"
)

func checkColumns() map[string]source.ColumnDef {
	return map[string]source.ColumnDef{
		"id":   {Name: "id", Type: "int", DataType: "int"},
		"qty":  {Name: "qty", Type: "decimal(10,2)", DataType: "decimal"},
		"code": {Name: "code", Type: "varchar(10)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_0900_ai_ci"},
		"bin":  {Name: "bin", Type: "varchar(10)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_bin"},
		"tok":  {Name: "tok", Type: "varbinary(16)", DataType: "varbinary"},
		"a":    {Name: "a", Type: "int", DataType: "int"},
		"b":    {Name: "b", Type: "int", DataType: "int"},
	}
}

func TestConvertSQLiteCheck(t *testing.T) {
	cases := []struct {
		name, clause string
		want         string
		caution      []string
	}{
		// MySQL writes the whole clause in parentheses, MariaDB does not; the
		// text goes into CHECK (...) either way.
		{"MySQL form", "(`id` > 0)", "`id` > 0", nil},
		{"MariaDB form", "`id` > 0", "`id` > 0", nil},
		// Column names do not depend on case; the clause may spell one as typed.
		{"a column spelled in another case", "(`ID` > 0)", "`ID` > 0", nil},
		{"parentheses that do not enclose the whole", "(`a` > 0) and (`b` < 5)", "(`a` > 0) and (`b` < 5)", nil},
		{"between and in", "((`a` between 1 and 9) and (`b` in (1,2,3)))", "(`a` between 1 and 9) and (`b` in (1,2,3))", nil},
		{"null test", "(`a` is not null)", "`a` is not null", nil},
		{"introducer is dropped", "(`bin` in (_utf8mb4'x',_utf8mb4'y'))", "`bin` in ('x','y')", []string{"a string literal"}},
		{"a case-insensitive column compared", "(`code` <> _utf8mb4'x')", "`code` <> 'x'",
			[]string{"a string literal", cautionCaseText}},
		{"a division", "((`a` / `b`) > 1)", "(`a` / `b`) > 1", []string{"a division"}},
		{"if() becomes CASE", "(if((`a` > 0),1,0) = 1)", "CASE WHEN (`a` > 0) THEN 1 ELSE 0 END = 1", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, caution, reason := convertCheck(sqliteDialect, nil, c.clause, checkColumns())
			if reason != "" {
				t.Fatalf("not converted: %s", reason)
			}
			if got != c.want {
				t.Errorf("expression = %q, want %q", got, c.want)
			}
			if !reflect.DeepEqual(caution, c.caution) {
				t.Errorf("caution = %q, want %q", caution, c.caution)
			}
		})
	}
}

func TestConvertSQLiteCheckRefused(t *testing.T) {
	cases := []struct{ name, clause, reason string }{
		{"a function that SQLite lacks", "(char_length(`code`) > 1)", "CHAR_LENGTH() cannot be converted to SQLite"},
		{"a keyword that SQLite lacks", "(`code` regexp 'x')", "REGEXP cannot be converted to SQLite"},
		{"an operator that SQLite lacks", "(`a` <=> 1)", "the operator <=> cannot be converted to SQLite"},
		{"a column that is not output", "(`gen` > 0)", "the column `gen`, which is not output"},
		{"a qualified column", "(`t`.`a` > 0)", "a qualified column name"},
		// SQLite holds DECIMAL as TEXT, and compares TEXT with a number as text.
		{"a DECIMAL column", "(`qty` > 5)", "the column `qty`, which SQLite holds as TEXT"},
		// SQLite holds it as BLOB, and a BLOB is never equal to a text literal.
		{"a binary column", "(`tok` <> _utf8mb4'')", "the column `tok`, which SQLite holds as BLOB"},
		// TRUE and FALSE are keywords of SQLite 3.23 and later; 3.7.16 is the oldest
		// version that is supported, and it reads them as column names.
		{"TRUE", "(`a` = true)", "TRUE cannot be converted to SQLite"},
		{"FALSE", "(`a` <> false)", "FALSE cannot be converted to SQLite"},
		{"a comment", "(`a` > 0 /* x */)", "the operator /* cannot be converted to SQLite"},
		{"an unterminated string", "(`code` = 'x)", "a string literal is unterminated"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, reason := convertCheck(sqliteDialect, nil, c.clause, checkColumns())
			if reason == "" {
				t.Fatalf("converted to %q, want it refused with %q", got, c.reason)
			}
			if !strings.Contains(reason, c.reason) {
				t.Errorf("reason = %q, want it to contain %q", reason, c.reason)
			}
		})
	}
}
