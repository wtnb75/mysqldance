package dump

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

// The server matches a foreign key under the collation of the column, and the
// mask hashes bytes (B-222): a child that finds its parent only under the
// collation stops the run.

const fkOpts = " DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci"

// fkRun dumps the databases into a directory that already has a file, with the
// given rules (the part under "rules:") and conditions. It returns the error and
// checks that a failed run left the directory as it was.
func fkRun(t *testing.T, e *env, dbs []string, rules string, where ...string) error {
	t.Helper()
	_, err := fkDump(t, e, os.Stderr, dbs, rules, where...)
	return err
}

// fkDump is fkRun that logs to log, and returns the files of the directory too.
func fkDump(t *testing.T, e *env, log io.Writer, dbs []string, rules string, where ...string) (map[string]string, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Source: e.cfg, DBs: dbs, OutDir: dir, Log: testLogger(log), MaskSalt: &salt, Where: where}
	if rules != "" {
		if opt.Mask, err = mask.Parse([]byte("version: 1\nrules:\n"+rules), mask.DefaultRegistry()); err != nil {
			t.Fatal(err)
		}
	}
	err = Run(context.Background(), opt)
	got := readFiles(t, dir)
	if err != nil && !reflect.DeepEqual(got, map[string]string{"keep.txt": "before"}) {
		t.Errorf("a failed run changed the output directory: %d files", len(got))
	}
	return got, err
}

// fkRules gives each column (DB.TABLE.COLUMN) the transform use.
func fkRules(use string, columns ...string) string {
	var b strings.Builder
	for _, c := range columns {
		fmt.Fprintf(&b, "  %s:\n    use: %s\n", c, use)
	}
	return b.String()
}

// wantBroken checks that err is the refusal of the listed foreign keys, with
// their counts, and holds no value.
func wantBroken(t *testing.T, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the run did not stop")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error lacks %q: %v", w, err)
		}
	}
	for _, v := range []string{"SECRET", "secret"} {
		if strings.Contains(err.Error(), v) {
			t.Errorf("the error holds a value: %v", err)
		}
	}
}

// pair creates a parent and a child whose key is a VARCHAR, with the rows.
func pair(t *testing.T, e *env, parent, child, collation, parents, children string) {
	t.Helper()
	opts := " DEFAULT CHARSET=utf8mb4 COLLATE=" + collation
	e.exec(t,
		"CREATE TABLE "+parent+" (code VARCHAR(40) NOT NULL PRIMARY KEY)"+opts,
		"CREATE TABLE "+child+" (id INT PRIMARY KEY, pcode VARCHAR(40) NULL, KEY (pcode), CONSTRAINT fk_"+child+" FOREIGN KEY (pcode) REFERENCES "+parent+" (code))"+opts,
		"INSERT INTO "+parent+" VALUES "+parents,
		"INSERT INTO "+child+" VALUES "+children,
	)
}

func TestMaskForeignKeyUnderCollation(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	pair(t, e, "p_case", "c_case", "utf8mb4_general_ci", "('SECRET-A')", "(1,'secret-a'),(2,'SECRET-A'),(3,'Secret-A')")
	pair(t, e, "p_space", "c_space", "utf8mb4_general_ci", "('SECRET-B')", "(1,'SECRET-B  ')")
	rules := fkRules("hash_keep_shape", db+".p_case.code", db+".c_case.pcode", db+".p_space.code", db+".c_space.pcode")
	err := fkRun(t, e, []string{db}, rules)
	// Every broken key is reported at once.
	wantBroken(t, err,
		`2 child row(s) of foreign key "fk_c_case"`, "`c_case` (`pcode`)", "`p_case` (`code`)",
		`1 child row(s) of foreign key "fk_c_space"`)
}

func TestMaskForeignKeyThatDoesNotStop(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// Bytes equal, an orphan and a NULL.
	pair(t, e, "p_same", "c_same", "utf8mb4_general_ci", "('SECRET-A')", "(1,'SECRET-A'),(2,NULL)")
	e.exec(t, "SET FOREIGN_KEY_CHECKS=0", "INSERT INTO c_same VALUES (3,'SECRET-Z')", "SET FOREIGN_KEY_CHECKS=1")
	// A _bin column is left alone, even with a trailing space.
	pair(t, e, "p_bin", "c_bin", "utf8mb4_bin", "('SECRET-B')", "(1,'SECRET-B ')")
	// A foreign key without rules.
	pair(t, e, "p_free", "c_free", "utf8mb4_general_ci", "('SECRET-C')", "(1,'secret-c')")
	// hash_uuid reads either case as the same id.
	e.exec(t,
		"CREATE TABLE p_uuid (code CHAR(36) NOT NULL PRIMARY KEY)"+fkOpts,
		"CREATE TABLE c_uuid (id INT PRIMARY KEY, pcode CHAR(36), KEY (pcode), FOREIGN KEY (pcode) REFERENCES p_uuid (code))"+fkOpts,
		"INSERT INTO p_uuid VALUES ('0190a5b4-1c2d-7e3f-8a9b-abcdefabcdef')",
		"INSERT INTO c_uuid VALUES (1,'0190A5B4-1C2D-7E3F-8A9B-ABCDEFABCDEF')",
	)
	rules := fkRules("hash_keep_shape", db+".p_same.code", db+".c_same.pcode", db+".p_bin.code", db+".c_bin.pcode") +
		fkRules("hash_uuid", db+".p_uuid.code", db+".c_uuid.pcode")
	if err := fkRun(t, e, []string{db}, rules); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A check that passes leaves the output as it is: the same data without the
// foreign keys, where nothing is checked, gives the same bytes.
func TestMaskForeignKeyThatPassesKeepsOutput(t *testing.T) {
	e := newEnv(t)
	dbs := []string{uniqueName(t), uniqueName(t)}
	var rules strings.Builder
	// A key in each database, so that the check has to change the default one.
	for _, db := range dbs {
		e.createDB(t, db)
		pair(t, e, "parent", "child", "utf8mb4_general_ci", "('SECRET-A'),('SECRET-B')", "(1,'SECRET-A'),(2,'SECRET-B'),(3,NULL)")
		rules.WriteString(fkRules("hash_keep_shape", db+".parent.code", db+".child.pcode"))
	}
	dump := func() (map[string]string, bool) {
		t.Helper()
		var log strings.Builder
		files, err := fkDump(t, e, &log, dbs, rules.String())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		return files, strings.Contains(log.String(), "checking the rows of a masked foreign key")
	}
	with, checked := dump()
	if !checked {
		t.Fatal("the key was not checked")
	}
	for _, db := range dbs {
		e.exec(t, "ALTER TABLE "+db+".child DROP FOREIGN KEY fk_child")
	}
	without, checked := dump()
	if checked {
		t.Fatal("a check ran without a foreign key")
	}
	// The constraint itself is the only difference that is expected.
	constraint := regexp.MustCompile(",\n *CONSTRAINT `fk_child` [^\n]*")
	var constraints, inserts int
	for name, content := range with {
		constraints += len(constraint.FindAllString(content, -1))
		inserts += strings.Count(content, "INSERT INTO `child`")
		with[name] = constraint.ReplaceAllString(content, "")
	}
	if constraints != len(dbs) || inserts < len(dbs) {
		t.Fatalf("the output holds %d constraints and %d INSERT of child", constraints, inserts)
	}
	if !reflect.DeepEqual(with, without) {
		for name := range with {
			if with[name] != without[name] {
				t.Errorf("%s differs", name)
			}
		}
		t.Errorf("the output differs: %d and %d files", len(with), len(without))
	}
}

// A parent key that is not unique can hold both spellings: the child finds the
// one with its bytes.
func TestMaskForeignKeyNonUniqueParent(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// MySQL 8.4 refuses such a key unless this is off; other servers do not
	// have the variable.
	_, _ = e.admin.ExecContext(context.Background(), "SET SESSION restrict_fk_on_non_standard_key = OFF")
	e.exec(t,
		"CREATE TABLE parent (id INT PRIMARY KEY, code VARCHAR(40) NOT NULL, KEY (code))"+fkOpts,
		"CREATE TABLE child (id INT PRIMARY KEY, pcode VARCHAR(40) NOT NULL, KEY (pcode), CONSTRAINT fk_nu FOREIGN KEY (pcode) REFERENCES parent (code))"+fkOpts,
		"INSERT INTO parent VALUES (1,'SECRET-A'),(2,'secret-a')",
		"INSERT INTO child VALUES (1,'secret-a'),(2,'SECRET-A')",
	)
	rules := fkRules("hash_keep_shape", db+".parent.code", db+".child.pcode")
	if err := fkRun(t, e, []string{db}, rules); err != nil {
		t.Fatalf("Run: %v", err)
	}
	e.exec(t, "INSERT INTO child VALUES (3,'Secret-A')")
	wantBroken(t, fkRun(t, e, []string{db}, rules), `1 child row(s) of foreign key "fk_nu"`)
}

// A key of several columns is joined by all of them, and only the transformed
// ones are compared byte for byte.
func TestMaskForeignKeyComposite(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (a VARCHAR(40) NOT NULL, b VARCHAR(40) NOT NULL, PRIMARY KEY (a, b))"+fkOpts,
		"CREATE TABLE child (id INT PRIMARY KEY, a VARCHAR(40), b VARCHAR(40), KEY (a, b), CONSTRAINT fk_two FOREIGN KEY (a, b) REFERENCES parent (a, b))"+fkOpts,
		"INSERT INTO parent VALUES ('SECRET-A','SECRET-B')",
		"INSERT INTO child VALUES (1,'SECRET-A','secret-b'),(2,NULL,'secret-b')",
	)
	rules := fkRules("hash_keep_shape", db+".parent.a", db+".child.a")
	if err := fkRun(t, e, []string{db}, rules); err != nil {
		t.Fatalf("only the column without a rule differs: %v", err)
	}
	e.exec(t, "INSERT INTO child VALUES (3,'secret-a','SECRET-B')")
	wantBroken(t, fkRun(t, e, []string{db}, rules), `1 child row(s) of foreign key "fk_two"`, "`child` (`a`, `b`)")
}

func TestMaskForeignKeySelfAndOtherDatabaseAndWhere(t *testing.T) {
	e := newEnv(t)
	db, other := uniqueName(t), uniqueName(t)
	e.createDB(t, other)
	e.exec(t,
		"CREATE TABLE parent (code VARCHAR(40) NOT NULL PRIMARY KEY)"+fkOpts,
		"INSERT INTO parent VALUES ('SECRET-P')",
	)
	e.createDB(t, db)
	// The child is named like the alias that the check gives the parent.
	e.exec(t,
		"CREATE TABLE fk_parent (id INT PRIMARY KEY, pcode VARCHAR(40), KEY (pcode), CONSTRAINT fk_other FOREIGN KEY (pcode) REFERENCES "+other+".parent (code))"+fkOpts,
		"INSERT INTO fk_parent VALUES (1,'SECRET-P'),(2,'secret-p')",
		"CREATE TABLE staff (id INT PRIMARY KEY, code VARCHAR(40) NOT NULL, boss VARCHAR(40), UNIQUE KEY (code), KEY (boss), CONSTRAINT fk_boss FOREIGN KEY (boss) REFERENCES staff (code))"+fkOpts,
		"INSERT INTO staff VALUES (1,'SECRET-S',NULL),(2,'SECRET-T','secret-s')",
	)
	dbs := []string{db, other}
	rules := fkRules("hash_keep_shape", other+".parent.code", db+".fk_parent.pcode", db+".staff.code", db+".staff.boss")
	wantBroken(t, fkRun(t, e, dbs, rules),
		`1 child row(s) of foreign key "fk_other"`, `1 child row(s) of foreign key "fk_boss"`)
	// The rows that --where leaves out do not stop the run. The condition may
	// name the table, and holds an OR.
	leftOut := []string{
		db + ".fk_parent=fk_parent.id = 1 OR fk_parent.id = 99",
		db + ".staff=staff.id = 1 OR staff.id = 99",
	}
	if err := fkRun(t, e, dbs, rules, leftOut...); err != nil {
		t.Fatalf("with the rows left out: %v", err)
	}
	err := fkRun(t, e, dbs, rules, db+".fk_parent=fk_parent.id = 1", db+".staff=staff.id = 2 OR staff.id = 99")
	wantBroken(t, err, `1 child row(s) of foreign key "fk_boss"`)
	if err != nil && strings.Contains(err.Error(), "fk_other") {
		t.Errorf("a row left out by --where is counted: %v", err)
	}
}

// Rules from the column comments alone are checked too.
func TestMaskForeignKeyFromTags(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (code VARCHAR(40) NOT NULL COMMENT '@mask:hash_keep_shape' PRIMARY KEY)"+fkOpts,
		"CREATE TABLE child (id INT PRIMARY KEY, pcode VARCHAR(40) COMMENT '@mask:hash_keep_shape', KEY (pcode), CONSTRAINT fk_tag FOREIGN KEY (pcode) REFERENCES parent (code))"+fkOpts,
		"INSERT INTO parent VALUES ('SECRET-A')",
		"INSERT INTO child VALUES (1,'secret-a')",
	)
	wantBroken(t, fkRun(t, e, []string{db}, ""), `1 child row(s) of foreign key "fk_tag"`)
}
