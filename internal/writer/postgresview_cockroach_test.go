package writer

import (
	"regexp"
	"strings"
	"testing"

	"mysqldance/internal/source"
)

// cockroachEnv has one table with a column of each type that CockroachDB tells
// apart in an IN list (B-296).
func cockroachEnv() pgViewEnv {
	col := func(name, typ, data string) source.ColumnDef {
		return source.ColumnDef{Name: name, Type: typ, DataType: data}
	}
	return newPGViewEnv(map[string]source.TableDef{
		"k": {Columns: []source.ColumnDef{
			col("i", "int", "int"), col("big", "bigint", "bigint"), col("dec", "decimal(10,2)", "decimal"),
			col("dbl", "double", "double"), col("d", "date", "date"), col("dt", "datetime", "datetime"),
			col("ts", "timestamp", "timestamp"), col("tm", "time", "time"), col("s", "varchar(10)", "varchar"),
			col("j", "json", "json"), col("y", "varbinary(10)", "varbinary"), col("bt", "bit(8)", "bit"),
			col("flag", "tinyint(1)", "tinyint"),
		}},
	})
}

// The accepted and refused shapes were measured on CockroachDB v26.4.0.
func TestConvertCockroachDBViewINTypes(t *testing.T) {
	for _, tt := range []struct {
		expr    string
		refused bool
	}{
		{"`i` in (`big`)", false},
		{"`i` in (`dec`)", false},
		{"`i` in (`i`,`dec`)", false},
		{"`dec` in (`i`)", true},
		{"`dec` in (`dec`,`dbl`)", false},
		{"`dbl` in (`dec`)", true},
		{"NULL in (`dec`,`i`)", true},
		{"NULL in (`dbl`,`dec`)", true},
		{"NULL in (`i`,`dec`)", false},
		{"`i` in (2.5)", true},
		{"`i` in (1,2.5)", true},
		{"`i` in (2.0,1e3)", false},
		{"NULL in (`i`,2.5)", true},
		{"NULL in (2.5,`i`)", true},
		{"2.5 in (`i`)", true},
		{"`dec` in (1,2.5)", false},
		{"NULL in (1,2.5)", false},
		{"`d` in (`dt`)", false},
		{"`dt` in (`d`)", true},
		{"`ts` in (`dt`)", true},
		{"NULL in (`d`,`ts`)", false},
		{"NULL in (`ts`,`d`)", true},
		{"`d` in ('2020-01-01',`d`)", false},
		{"`d` in (`tm`)", true},
		{"`s` in (`j`)", true},
		{"`j` in ('1')", false},
		{"`s` in (`y`)", true},
		{"`s` in (1)", true},
		{"`d` in (1)", true},
		{"`bt` in (0,1)", true},
		// A list of up to three columns is typed from left to right.
		{"NULL in (`i`,`dbl`,`dec`)", true},
		{"NULL in (`i`,`dec`,`dbl`)", false},
		{"NULL in (`i`,`dec`,2.5)", false},
		{"`i` in (`i`,`dec`,2.5)", false},
		{"2.5 in (`i`,`dec`)", false},
		{"2.5 in (`i`,1)", true},
		{"NULL in (`bt`,1)", true},
		{"NULL in (`bt`,`bt`)", false},
		// An expression may set the type of the list, so the order of the
		// columns after it is not judged.
		{"NULL in ((`i` + 0.5),`dec`,`i`)", false},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			body := "select (" + qualify(tt.expr) + ") AS `v` from `k`"
			stmt, _, reason := convertCockroachDBView("v", "CREATE VIEW `v` AS "+body, cockroachEnv())
			switch {
			case tt.refused && (stmt != "" || !strings.Contains(reason, "CockroachDB does not allow")):
				t.Errorf("stmt = %q, reason = %q, want a refusal", stmt, reason)
			case !tt.refused && (stmt == "" || reason != ""):
				t.Errorf("not output: %s", reason)
			}
		})
	}
}

// NULL IN (flag, x) is output with a caution when the type of x is not known.
func TestConvertCockroachDBViewINCaution(t *testing.T) {
	for _, tt := range []struct {
		expr      string
		cautioned bool
	}{
		{"NULL in (`flag`,(`i` + 1))", true},
		{"NULL in (`flag`,'x')", true},
		{"NULL in (`flag`,false)", false},
		{"`i` in (1,(`i` + 1))", false},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			body := "select (" + qualify(tt.expr) + ") AS `v` from `k`"
			stmt, caution, reason := convertCockroachDBView("v", "CREATE VIEW `v` AS "+body, cockroachEnv())
			if stmt == "" {
				t.Fatalf("not output: %s", reason)
			}
			got := strings.Contains(strings.Join(caution, ";"), pgMayRefusePrefix)
			if got != tt.cautioned {
				t.Errorf("caution = %q, want cautioned %v", caution, tt.cautioned)
			}
		})
	}
}

// A column read through another view keeps its type.
func TestConvertCockroachDBViewINThroughView(t *testing.T) {
	env := cockroachEnv()
	env.Views = map[string]map[string]pgColumn{}
	_, _, reason := convertCockroachDBView("v1", "CREATE VIEW `v1` AS select `k`.`flag` AS `flag`,`k`.`i` AS `n` from `k`", env)
	if reason != "" {
		t.Fatalf("v1 not output: %s", reason)
	}
	stmt, _, reason := convertCockroachDBView("v2", "CREATE VIEW `v2` AS select (NULL in (`v1`.`flag`,`v1`.`n`)) AS `x` from `v1`", env)
	if stmt != "" || !strings.Contains(reason, "CockroachDB does not allow") {
		t.Errorf("stmt = %q, reason = %q, want a refusal", stmt, reason)
	}
}

// qualify writes the columns of cockroachEnv as SHOW CREATE VIEW does.
func qualify(expr string) string {
	return columnRef.ReplaceAllString(expr, "`k`.$0")
}

var columnRef = regexp.MustCompile("`[a-z]+`")
