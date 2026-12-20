package kanon

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
)

const dumpSchemaHead = "\\C utf8mb4\nSET NAMES utf8mb4;\nSET TIME_ZONE='+00:00';\nSET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\n" +
	"SET FOREIGN_KEY_CHECKS=0;\nSET UNIQUE_CHECKS=0;\n\nCREATE DATABASE IF NOT EXISTS `shop` /*!40100 DEFAULT CHARACTER SET utf8mb4 */;\nUSE `shop`;\n"

const dumpSchema = dumpSchemaHead +
	"\nDROP TABLE IF EXISTS `empty_t`;\nCREATE TABLE `empty_t` (\n  `z` int DEFAULT NULL\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;\n" +
	"\nDROP TABLE IF EXISTS `people`;\nCREATE TABLE `people` (\n  `id` int NOT NULL,\n  `zip` char(8) NOT NULL,\n  `born` date DEFAULT NULL,\n" +
	"  `name` varchar(20) DEFAULT NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;\n"

func insertBlock(table string, rows ...string) string {
	var s strings.Builder
	s.WriteString("INSERT INTO `" + table + "` VALUES\n")
	for i, r := range rows {
		sep := ",\n"
		if i == len(rows)-1 {
			sep = ";\n"
		}
		s.WriteString(r + sep)
	}
	return s.String()
}

// writeDumpDir writes files (name to text) into a new directory. A name ending
// in ".gz" is compressed.
func writeDumpDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		data := []byte(text)
		if strings.HasSuffix(name, ".gz") {
			var b bytes.Buffer
			zw := gzip.NewWriter(&b)
			if _, err := zw.Write(data); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			data = b.Bytes()
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func quasiRules(t *testing.T, yaml string) *mask.Rules {
	t.Helper()
	r, err := mask.Parse([]byte(yaml), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const quasiZipBorn = "version: 1\nrules:\n  shop.people.zip:\n    quasi: true\n  shop.people.born:\n    quasi: true\n  shop.empty_t.z:\n    quasi: true\n"

// The rows of one table in two INSERT statements, an empty table, NULL as one
// value, and 'A' and 'a' as two.
func TestRunDumpCountsGroups(t *testing.T) {
	data := datafile.Header("shop") +
		insertBlock("people", "(1,'A','2000-01-01','n1')", "(2,'A','2000-01-01','n2')", "(3,'a','2000-01-01','n3')") +
		insertBlock("people", "(4,'B',NULL,'n4')", "(5,'B',NULL,'n5')", "(6,'B',NULL,'n6')")
	dir := writeDumpDir(t, map[string]string{
		"shop.00-schema.sql":       dumpSchema,
		"shop.10-data.people.sql":  data,
		"shop.10-data.empty_t.sql": datafile.Header("shop"),
	})
	got, err := RunDump(context.Background(), DumpOptions{Dir: dir, Rules: quasiRules(t, quasiZipBorn), K: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Table != "empty_t" || got[1].Table != "people" {
		t.Fatalf("reports = %+v", got)
	}
	if e := got[0]; e.Rows != 0 || e.Groups != 0 || e.MinK != nil || e.Below == nil || *e.Below != 0 {
		t.Errorf("empty table = %+v", e)
	}
	p := got[1]
	if p.Rows != 6 || p.Groups != 3 || *p.MinK != 1 || p.Dist.K1 != 1 || p.Dist.K2 != 2 || p.Dist.K3 != 3 || *p.Below != 3 {
		t.Errorf("people = %+v", p)
	}
	if !AnyBelow(got) {
		t.Error("rows under k = 3 must be a violation")
	}
}

func TestRunDumpReadsCompressedFiles(t *testing.T) {
	data := datafile.Header("shop") + insertBlock("people", "(1,'A',NULL,'x')", "(2,'A',NULL,'y')")
	dir := writeDumpDir(t, map[string]string{
		"shop.00-schema.sql.gz":      dumpSchema,
		"shop.10-data.people.sql.gz": data,
	})
	got, err := RunDump(context.Background(), DumpOptions{Dir: dir, Rules: quasiRules(t, quasiZipBorn)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Rows != 2 || got[1].Groups != 1 || *got[1].MinK != 2 || got[1].Below != nil {
		t.Errorf("reports = %+v", got)
	}
}

// The column separator and NULL must not be mistaken for a value: ('a','bc') and
// ('ab','c') are two groups, and NULL and the string 'NULL' are two.
func TestDumpCounterKeepsValuesApart(t *testing.T) {
	schema := dumpSchemaHead + "\nDROP TABLE IF EXISTS `t`;\nCREATE TABLE `t` (\n  `a` varchar(10) DEFAULT NULL,\n  `b` varchar(10) DEFAULT NULL\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;\n"
	data := datafile.Header("shop") + insertBlock("t",
		"('a','bc')", "('ab','c')", "(NULL,'x')", "('NULL','x')", "('','')", "(NULL,NULL)", "(NULL,NULL)")
	dir := writeDumpDir(t, map[string]string{"shop.00-schema.sql": schema, "shop.10-data.t.sql": data})
	rules := quasiRules(t, "version: 1\nrules:\n  shop.t.a:\n    quasi: true\n  shop.t.b:\n    quasi: true\n")
	got, err := RunDump(context.Background(), DumpOptions{Dir: dir, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Rows != 7 || got[0].Groups != 6 || got[0].Dist.K1 != 5 || got[0].Dist.K2 != 2 {
		t.Errorf("report = %+v", got)
	}
}

// A masked dump has another k than the values before the masking.
func TestRunDumpMaskedValuesChangeK(t *testing.T) {
	before := datafile.Header("shop") + insertBlock("people", "(1,'A','2000-01-01','n1')", "(2,'B','2000-01-02','n2')", "(3,'C','2000-01-03','n3')")
	after := datafile.Header("shop") + insertBlock("people", "(1,'A','2000-01-01','n1')", "(2,'A','2000-01-01','n2')", "(3,'A','2000-01-01','n3')")
	rules := quasiRules(t, quasiZipBorn)
	var mins []int64
	for _, data := range []string{before, after} {
		dir := writeDumpDir(t, map[string]string{"shop.00-schema.sql": dumpSchema, "shop.10-data.people.sql": data})
		got, err := RunDump(context.Background(), DumpOptions{Dir: dir, Rules: rules})
		if err != nil {
			t.Fatal(err)
		}
		mins = append(mins, *got[1].MinK)
	}
	if mins[0] != 1 || mins[1] != 3 {
		t.Errorf("k before and after the masking = %v, want [1 3]", mins)
	}
}

func TestRunDumpErrors(t *testing.T) {
	dir := writeDumpDir(t, map[string]string{
		"shop.00-schema.sql":      dumpSchema,
		"shop.10-data.people.sql": datafile.Header("shop") + "INSERT INTO `people` VALUES\n(1,'SECRET'\n",
	})
	good := quasiRules(t, quasiZipBorn)
	_, err := RunDump(context.Background(), DumpOptions{Dir: dir, Rules: good})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("a broken data file: %v (it must fail and not hold a value)", err)
	}
	ok := writeDumpDir(t, map[string]string{"shop.00-schema.sql": dumpSchema})
	for name, yaml := range map[string]string{
		"no such column":  "version: 1\nrules:\n  shop.people.nope:\n    quasi: true\n",
		"no mark":         "version: 1\nrules:\n  shop.people.zip:\n    use: nullify\n",
		"other database":  "version: 1\nrules:\n  blog.people.zip:\n    quasi: true\n",
		"not in the dump": "version: 1\nrules:\n  shop.nothing.zip:\n    quasi: true\n",
	} {
		if _, err := RunDump(context.Background(), DumpOptions{Dir: ok, Rules: quasiRules(t, yaml)}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := RunDump(context.Background(), DumpOptions{Dir: t.TempDir(), Rules: good}); err == nil {
		t.Error("a directory without a dump was accepted")
	}
	if _, err := RunDump(context.Background(), DumpOptions{Dir: ok}); err == nil {
		t.Error("no rules was accepted")
	}
}

func TestSizesOfIsInOrderOfSize(t *testing.T) {
	counts := map[[16]byte]int64{{1}: 3, {2}: 1, {3}: 3, {4}: 2}
	got := sizesOf(counts)
	want := []SizeCount{{Size: 1, Groups: 1}, {Size: 2, Groups: 1}, {Size: 3, Groups: 2}}
	if len(got) != len(want) {
		t.Fatalf("sizes = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sizes = %v, want %v", got, want)
		}
	}
}
