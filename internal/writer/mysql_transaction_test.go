package writer

import (
	"bytes"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// The header of a data file of database d, as written before B-243.
const headerBeforeB243 = "\\C utf8mb4\n" +
	"SET NAMES utf8mb4;\n" +
	"SET TIME_ZONE='+00:00';\n" +
	"SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\n" +
	"SET FOREIGN_KEY_CHECKS=0;\n" +
	"SET UNIQUE_CHECKS=0;\n"

func renderMySQL(t *testing.T, w Writer, rows int) []string {
	t.Helper()
	tab := source.TableInfo{Name: "t", Columns: []sqlvalue.Column{intCol("id")}, OrderBy: []string{"id"}}
	var out []string
	for _, p := range dataParts(w, "d", tab, intRows(rows)) {
		var b bytes.Buffer
		if err := p(&b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b.String())
	}
	return out
}

func TestMySQLDataFileIsOneTransaction(t *testing.T) {
	got := renderMySQL(t, NewMySQL(datafile.Options{}), 2)
	want := headerBeforeB243 + "USE `d`;\n" +
		"START TRANSACTION;\n" +
		"INSERT INTO `t` VALUES\n(0),\n(1);\n" +
		"COMMIT;\n"
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// --no-transaction writes the bytes that were written before B-243.
func TestMySQLDataFileWithoutTransaction(t *testing.T) {
	got := renderMySQL(t, NewMySQL(datafile.Options{}).WithTransaction(false), 2)
	want := headerBeforeB243 + "USE `d`;\n" +
		"INSERT INTO `t` VALUES\n(0),\n(1);\n"
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestMySQLEmptyTableHasNoTransaction(t *testing.T) {
	got := renderMySQL(t, NewMySQL(datafile.Options{}), 0)
	want := headerBeforeB243 + "USE `d`;\n"
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The marker of masked output stays in the header, before the transaction.
func TestMySQLTransactionAfterMarker(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	w.SetMarker("-- marker")
	got := renderMySQL(t, w, 1)
	want := headerBeforeB243 + "-- marker\nUSE `d`;\nSTART TRANSACTION;\nINSERT INTO `t` VALUES\n(0);\nCOMMIT;\n"
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
