package dumpread

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
)

const schemaHead = "\\C utf8mb4\nSET NAMES utf8mb4;\nSET TIME_ZONE='+00:00';\nSET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\n" +
	"SET FOREIGN_KEY_CHECKS=0;\nSET UNIQUE_CHECKS=0;\n\nCREATE DATABASE IF NOT EXISTS `app` /*!40100 DEFAULT CHARACTER SET utf8mb4 */;\nUSE `app`;\n"

const createUsers = "CREATE TABLE `users` (\n  `id` int NOT NULL AUTO_INCREMENT,\n  `mail` varchar(100) DEFAULT NULL,\n" +
	"  `note` text CHARACTER SET latin1 COLLATE latin1_bin,\n  `blob_c` blob,\n" +
	"  `up` varchar(100) GENERATED ALWAYS AS (upper(`mail`)) VIRTUAL,\n" +
	"  `hidden` varchar(20) DEFAULT NULL /*!80023 INVISIBLE */,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"

func writeDump(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func schemaFile(creates ...string) string {
	var s strings.Builder
	s.WriteString(schemaHead)
	for _, c := range creates {
		name, _, _ := strings.Cut(strings.SplitN(c, "`", 3)[1], "`")
		s.WriteString("\nDROP TABLE IF EXISTS `" + name + "`;\n" + c + ";\n")
	}
	return s.String()
}

func dataFile(table, cols string, rows ...string) string {
	s := datafile.Header("app")
	if len(rows) == 0 {
		return s
	}
	s += "INSERT INTO `" + table + "`" + cols + " VALUES\n"
	for i, r := range rows {
		sep := ",\n"
		if i == len(rows)-1 {
			sep = ";\n"
		}
		s += r + sep
	}
	return s
}

type cellRows [][]string // a "<nil>" is NULL

func readAll(t *testing.T, dir, table string, columns []string) (cellRows, error) {
	t.Helper()
	r, err := Open(dir, nil)
	if err != nil {
		return nil, err
	}
	if err := r.Use(context.Background(), "app"); err != nil {
		return nil, err
	}
	var out cellRows
	err = r.EachCells(context.Background(), table, columns, source.Sample{}, func(cells []sql.RawBytes) error {
		row := make([]string, len(cells))
		for i, c := range cells {
			if c == nil {
				row[i] = "<nil>"
			} else {
				row[i] = string(c)
			}
		}
		out = append(out, row)
		return nil
	})
	return out, err
}

func TestReadsValuesLikeTheDatabaseGivesThem(t *testing.T) {
	dir := writeDump(t, map[string]string{
		"app.00-schema.sql": schemaFile(createUsers),
		"app.10-data.users.sql": dataFile("users", " (`id`, `mail`, `note`, `blob_c`, `hidden`)",
			`(1,'a@example.com','it\'s a \\ path\nnext',0xDEADBEEF,'h1')`,
			`(2,NULL,'',0x,NULL)`,
			`(3,'x''y','say \"hi\"\r\0\Z',''  ,'')`,
		),
	})
	got, err := readAll(t, dir, "users", []string{"id", "mail", "note", "blob_c", "hidden"})
	if err != nil {
		t.Fatal(err)
	}
	want := cellRows{
		{"1", "a@example.com", "it's a \\ path\nnext", "\xde\xad\xbe\xef", "h1"},
		{"2", "<nil>", "", "", "<nil>"},
		{"3", "x'y", "say \"hi\"\r\x00\x1a", "", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	for i := range want {
		if strings.Join(got[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestEmptyStringIsNotNull(t *testing.T) {
	dir := writeDump(t, map[string]string{
		"app.00-schema.sql":     schemaFile(createUsers),
		"app.10-data.users.sql": dataFile("users", " (`id`, `mail`)", `(1,'')`, `(2,NULL)`),
	})
	r, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Use(context.Background(), "app")
	var nils []bool
	err = r.EachCells(context.Background(), "users", []string{"mail"}, source.Sample{}, func(c []sql.RawBytes) error {
		nils = append(nils, c[0] == nil)
		return nil
	})
	if err != nil || len(nils) != 2 || nils[0] || !nils[1] {
		t.Errorf("nils = %v, err = %v; want [false true]", nils, err)
	}
}

func TestInsertWithoutAColumnListSkipsGeneratedAndInvisible(t *testing.T) {
	dir := writeDump(t, map[string]string{
		"app.00-schema.sql":     schemaFile(createUsers),
		"app.10-data.users.sql": dataFile("users", "", `(1,'m','n',0x00)`),
	})
	r, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Use(context.Background(), "app")
	tables, _ := r.Tables(context.Background())
	var names []string
	for _, c := range tables[0].Columns {
		names = append(names, c.Name)
	}
	// The scan sees the columns a SELECT gives: not the generated one, the invisible one too.
	if strings.Join(names, ",") != "id,mail,note,blob_c,hidden" {
		t.Errorf("columns = %v", names)
	}
	got, err := readAll(t, dir, "users", []string{"id", "note"})
	if err != nil || len(got) != 1 || got[0][0] != "1" || got[0][1] != "n" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestReadsGzipFiles(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(dataFile("users", " (`id`, `mail`)", `(1,'a@example.com')`)))
	_ = zw.Close()
	dir := writeDump(t, map[string]string{
		"app.00-schema.sql":        schemaFile(createUsers),
		"app.10-data.users.sql.gz": buf.String(),
	})
	got, err := readAll(t, dir, "users", []string{"mail"})
	if err != nil || len(got) != 1 || got[0][0] != "a@example.com" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestColumnTypes(t *testing.T) {
	dir := writeDump(t, map[string]string{"app.00-schema.sql": schemaFile(createUsers)})
	r, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := r.Catalog([]string{"app"})
	if err != nil {
		t.Fatal(err)
	}
	cols := cat.Databases["app"][0].Columns
	want := []struct {
		name, ctype, charset string
		nullable, generated  bool
	}{
		{"id", "int", "", false, false},
		{"mail", "varchar(100)", "utf8mb4", true, false},
		{"note", "text", "latin1", true, false},
		{"blob_c", "blob", "", true, false},
		{"up", "varchar(100)", "utf8mb4", true, true},
		{"hidden", "varchar(20)", "utf8mb4", true, false},
	}
	if len(cols) != len(want) {
		t.Fatalf("columns = %+v", cols)
	}
	for i, w := range want {
		c := cols[i]
		if c.Name != w.name || c.ColumnType != w.ctype || c.CharacterSet != w.charset || c.Nullable != w.nullable || c.Generated != w.generated {
			t.Errorf("column %d = %+v, want %+v", i, c, w)
		}
	}
	if cols[3].TypeName != "BLOB" {
		t.Errorf("type name of blob_c = %q", cols[3].TypeName)
	}
}

// Rows that cannot be read stop the read with an error that holds no value.
func TestUnreadableInputIsAnErrorWithoutValues(t *testing.T) {
	const secret = "s3cr3t-value"
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"unterminated string": {
			map[string]string{"app.10-data.users.sql": dataFile("users", " (`id`, `mail`)", `(1,'`+secret+`)`)}, "line 9",
		},
		"too few values": {
			map[string]string{"app.10-data.users.sql": dataFile("users", " (`id`, `mail`)", `(1,'`+secret+`',2)`)}, "3 values",
		},
		"bad hex": {
			map[string]string{"app.10-data.users.sql": dataFile("users", " (`id`, `mail`)", `(1,0xZ`+secret+`)`)}, "line",
		},
		"not a statement": {
			map[string]string{"app.10-data.users.sql": datafile.Header("app") + "DROP TABLE x; -- " + secret + "\n"}, "not a statement",
		},
		"row outside an insert": {
			map[string]string{"app.10-data.users.sql": datafile.Header("app") + "(1,'" + secret + "');\n"}, "outside an INSERT",
		},
		"no end": {
			map[string]string{"app.10-data.users.sql": dataFile("users", " (`id`, `mail`)", `(1,'`+secret+`')`) + ""}, "ends inside",
		},
		"no CREATE TABLE": {
			map[string]string{"app.10-data.ghost.sql": dataFile("ghost", "", `(1,'`+secret+`')`)}, "no CREATE TABLE",
		},
		"unknown column": {
			map[string]string{"app.10-data.users.sql": dataFile("users", " (`id`, `nope`)", `(1,'`+secret+`')`)}, "column",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"app.00-schema.sql": schemaFile(createUsers)}
			maps.Copy(files, c.files)
			if name == "no end" {
				files["app.10-data.users.sql"] = strings.TrimSuffix(files["app.10-data.users.sql"], ";\n") + ",\n"
			}
			_, err := readAll(t, writeDump(t, files), "users", []string{"id", "mail"})
			if err == nil {
				t.Fatal("no error")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error holds a value: %v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want it to mention %q", err, c.want)
			}
		})
	}
}

func TestADirectoryWithoutASchemaFileIsRefused(t *testing.T) {
	if _, err := Open(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("err = %v", err)
	}
}

// A directory of --format jsonl output is an error, not an empty result: scan
// and scan-k read SQL dumps only.
func TestAJSONLinesDumpIsRefused(t *testing.T) {
	dir := writeDump(t, map[string]string{
		"app.00-schema.json":  `{"database":"app","tables":[]}`,
		"app.10-data.t.jsonl": "{\"id\":1}\n",
	})
	_, err := Open(dir, nil)
	if err == nil {
		t.Fatal("a JSON Lines directory was accepted")
	}
	for _, want := range []string{"JSON Lines", "--format jsonl", "cannot read"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to mention %q", err, want)
		}
	}
}

func TestParseRowEnds(t *testing.T) {
	_, end, err := parseRow([]byte("(1,'a'),"), nil)
	if err != nil || end != ',' {
		t.Errorf("end = %q, err = %v", end, err)
	}
	_, end, err = parseRow([]byte("(b'101',-0e0);"), nil)
	if err != nil || end != ';' {
		t.Errorf("end = %q, err = %v", end, err)
	}
	for _, bad := range []string{"1,2)", "(1,2", "(1,2)x", "(1,2) ,", "()", "(1,'a'", "(1 2)"} {
		if _, _, err := parseRow([]byte(bad), nil); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
