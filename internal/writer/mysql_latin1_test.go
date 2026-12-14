package writer

import (
	"bytes"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
)

const latin1TableCreate = "CREATE TABLE `t` (\n  `id` int NOT NULL,\n  `a` varchar(10) DEFAULT NULL,\n  `b` varchar(10) DEFAULT NULL\n) ENGINE=InnoDB DEFAULT CHARSET=latin1"

func latin1Schema() Schema {
	return Schema{DB: "d", CreateDatabase: "CREATE DATABASE `d`", Tables: []source.TableInfo{
		{Name: "t", Create: latin1TableCreate},
		{Name: "u", Create: latin1TableCreate},
	}}
}

func TestMySQLSchemaRewritesTheLatin1Columns(t *testing.T) {
	s := latin1Schema()
	s.Latin1Columns = map[string][]schemafile.ColumnRewrite{
		"t": {{Column: "a", Type: "varchar(10)", From: "latin1_swedish_ci", To: "utf8mb4_general_ci"}},
	}
	var got bytes.Buffer
	if err := NewMySQL(datafile.Options{}).WriteSchema(&got, s); err != nil {
		t.Fatal(err)
	}
	out := got.String()
	if n := strings.Count(out, "`a` varchar(10) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci DEFAULT NULL"); n != 1 {
		t.Errorf("column a of t rewritten %d times in:\n%s", n, out)
	}
	// Neither the other column nor the other table, nor the table's own character set.
	if n := strings.Count(out, "`b` varchar(10) DEFAULT NULL"); n != 2 {
		t.Errorf("column b untouched %d times, want 2, in:\n%s", n, out)
	}
	if n := strings.Count(out, "DEFAULT CHARSET=latin1"); n != 2 {
		t.Errorf("DEFAULT CHARSET=latin1 appears %d times, want 2", n)
	}
}

// Without a rewrite, the schema is what it was.
func TestMySQLSchemaWithoutLatin1ColumnsIsUnchanged(t *testing.T) {
	s := latin1Schema()
	var plain bytes.Buffer
	if err := NewMySQL(datafile.Options{}).WriteSchema(&plain, s); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	err := schemafile.Write(&want, "d", "CREATE DATABASE `d`", []schemafile.Table{
		{Name: "t", Create: latin1TableCreate}, {Name: "u", Create: latin1TableCreate}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if plain.String() != want.String() {
		t.Errorf("got %q, want %q", plain.String(), want.String())
	}
}

func TestMySQLSchemaRefusesARewriteItCannotApply(t *testing.T) {
	for name, cols := range map[string]map[string][]schemafile.ColumnRewrite{
		"unknown table":  {"nope": {{Column: "a", Type: "varchar(10)", From: "latin1_bin", To: "utf8mb4_bin"}}},
		"unknown column": {"t": {{Column: "zz", Type: "varchar(10)", From: "latin1_bin", To: "utf8mb4_bin"}}},
	} {
		s := latin1Schema()
		s.Latin1Columns = cols
		var got bytes.Buffer
		err := NewMySQL(datafile.Options{}).WriteSchema(&got, s)
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
