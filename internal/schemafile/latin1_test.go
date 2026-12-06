package schemafile

import (
	"strings"
	"testing"
)

const latin1Create = "CREATE TABLE `t` (\n" +
	"  `id` int NOT NULL,\n" +
	"  `plain` varchar(10) DEFAULT NULL,\n" +
	"  `coll` char(3) COLLATE latin1_bin NOT NULL,\n" +
	"  `full` text CHARACTER SET latin1 COLLATE latin1_general_ci COMMENT 'a COLLATE b, (x)',\n" +
	"  `we``ird` varchar(5) CHARACTER SET latin1 COLLATE latin1_swedish_ci DEFAULT 'q',\n" +
	"  `keep` varchar(5) CHARACTER SET latin1 COLLATE latin1_swedish_ci DEFAULT NULL,\n" +
	"  PRIMARY KEY (`id`),\n" +
	"  KEY `k` (`plain`)\n" +
	") ENGINE=InnoDB DEFAULT CHARSET=latin1"

func TestRewriteLatin1Columns(t *testing.T) {
	got, err := RewriteLatin1Columns(latin1Create, []ColumnRewrite{
		{Column: "plain", Type: "varchar(10)", From: "latin1_swedish_ci", To: "utf8mb4_general_ci"},
		{Column: "coll", Type: "char(3)", From: "latin1_bin", To: "utf8mb4_bin"},
		{Column: "full", Type: "text", From: "latin1_general_ci", To: "utf8mb4_general_ci"},
		{Column: "we`ird", Type: "varchar(5)", From: "latin1_swedish_ci", To: "utf8mb4_general_ci"},
	})
	if err != nil {
		t.Fatalf("RewriteLatin1Columns: %v", err)
	}
	want := "CREATE TABLE `t` (\n" +
		"  `id` int NOT NULL,\n" +
		"  `plain` varchar(10) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci DEFAULT NULL,\n" +
		"  `coll` char(3) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,\n" +
		"  `full` text CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci COMMENT 'a COLLATE b, (x)',\n" +
		"  `we``ird` varchar(5) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci DEFAULT 'q',\n" +
		"  `keep` varchar(5) CHARACTER SET latin1 COLLATE latin1_swedish_ci DEFAULT NULL,\n" +
		"  PRIMARY KEY (`id`),\n" +
		"  KEY `k` (`plain`)\n" +
		") ENGINE=InnoDB DEFAULT CHARSET=latin1"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRewriteLatin1ColumnsWithNothingToDoReturnsTheStatement(t *testing.T) {
	got, err := RewriteLatin1Columns(latin1Create, nil)
	if err != nil || got != latin1Create {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestRewriteLatin1ColumnsRefusesWhatItCannotRead(t *testing.T) {
	sw := "latin1_swedish_ci"
	for name, c := range map[string]struct {
		create string
		col    ColumnRewrite
		want   string
	}{
		"no such column": {latin1Create, ColumnRewrite{Column: "nope", Type: "int", From: sw, To: "x"}, "nope"},
		"other type":     {latin1Create, ColumnRewrite{Column: "plain", Type: "varchar(100)", From: sw, To: "x"}, "plain"},
		"type prefix":    {latin1Create, ColumnRewrite{Column: "plain", Type: "varchar(1", From: sw, To: "x"}, "plain"},
		"collation differs from the line": {latin1Create,
			ColumnRewrite{Column: "coll", Type: "char(3)", From: sw, To: "x"}, "coll"},
		"collation differs, full clause": {latin1Create,
			ColumnRewrite{Column: "full", Type: "text", From: "latin1_bin", To: "x"}, "full"},
		"another character set": {strings.Replace(latin1Create, "`full` text CHARACTER SET latin1", "`full` text CHARACTER SET utf8mb3", 1),
			ColumnRewrite{Column: "full", Type: "text", From: "latin1_general_ci", To: "x"}, "full"},
		"character set without a collation": {strings.Replace(latin1Create, " COLLATE latin1_general_ci COMMENT", " COMMENT", 1),
			ColumnRewrite{Column: "full", Type: "text", From: "latin1_general_ci", To: "x"}, "full"},
		"collation is only a prefix": {latin1Create,
			ColumnRewrite{Column: "coll", Type: "char(3)", From: "latin1_b", To: "x"}, "coll"},
		"the same column twice": {latin1Create, ColumnRewrite{Column: "plain", Type: "varchar(10)", From: sw, To: "x"}, ""},
		"not a CREATE TABLE":    {"garbage", ColumnRewrite{Column: "a", Type: "int", From: sw, To: "x"}, ""},
	} {
		cols := []ColumnRewrite{c.col}
		if name == "the same column twice" {
			cols = append(cols, c.col)
		}
		got, err := RewriteLatin1Columns(c.create, cols)
		if err == nil {
			t.Errorf("%s: no error, got %q", name, got)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not mention %q", name, err, c.want)
		}
	}
}
