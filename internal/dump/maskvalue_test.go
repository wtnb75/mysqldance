package dump

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/maskvalue"
)

const maskValueSalt = "0123456789abcdef-test-salt"

// maskValueSetup makes a table of emails, the rules for it, and the dump of it
// with the given salt. It returns the database, the rules, the emails and what
// the dump wrote.
func maskValueSetup(t *testing.T, e *env, salt *mask.Salt) (db string, rules *mask.Rules, emails []string, dumped string) {
	t.Helper()
	db = uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "USE "+db,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(200), name VARCHAR(40))",
		"INSERT INTO users VALUES (1,'alice@real.example','Alice Smith'),(2,'bob@real.example','Bob Jones'),"+
			"(3,'carol@real.example','Carol White')")
	var err error
	rules, err = mask.Parse([]byte("version: 1\nrules:\n"+
		"  "+db+".users.email:\n    use: hash_keep_shape\n"+
		"  "+db+".users.name:\n    use: hash_keep_shape\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "out")
	if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Mask: rules, MaskSalt: salt, Log: testLogger(&bytes.Buffer{})}); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no dump files: %v", err)
	}
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	return db, rules, []string{"alice@real.example", "bob@real.example", "carol@real.example"}, all.String()
}

// maskValueOf runs mask-value for a column against the server.
func maskValueOf(t *testing.T, e *env, rules *mask.Rules, salt *mask.Salt, column string, values []string) ([]string, error) {
	t.Helper()
	var out bytes.Buffer
	err := maskvalue.Execute(context.Background(), maskvalue.Options{
		Source: e.cfg, Column: column, Rules: rules, Salt: salt,
		In: strings.NewReader(strings.Join(values, "\n") + "\n"), Out: &out, Log: testLogger(&bytes.Buffer{}),
	})
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n"), nil
}

// The value mask-value gives for an input is the value the dump writes for the
// row that holds it, with a salt and with a mask context (B-200).
func TestMaskValueMatchesTheDump(t *testing.T) {
	for _, context := range []string{"", "staging-a"} {
		t.Run("context="+context, func(t *testing.T) {
			e := newEnv(t)
			salt, err := mask.LoadSalt("", func(string) string { return maskValueSalt })
			if err != nil {
				t.Fatal(err)
			}
			if context != "" {
				if salt, err = salt.WithContext(context); err != nil {
					t.Fatal(err)
				}
			}
			db, rules, emails, dumped := maskValueSetup(t, e, &salt)
			got, err := maskValueOf(t, e, rules, &salt, db+".users.email", emails)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(emails) {
				t.Fatalf("got %d lines, want %d: %q", len(got), len(emails), got)
			}
			for i, m := range got {
				// The record of the row with this id holds the value: the email is the
				// second field, after the id.
				rec := dumpRecord(dumped, i+1)
				if m == emails[i] || !strings.Contains(rec, ",'"+m+"',") {
					t.Errorf("line %d: %q is not the dump's value of %q (record %q)", i+1, m, emails[i], rec)
				}
				if strings.Contains(dumped, emails[i]) {
					t.Errorf("the dump holds %q", emails[i])
				}
			}
			// Another context gives other values.
			if context != "" {
				plain, err := mask.LoadSalt("", func(string) string { return maskValueSalt })
				if err != nil {
					t.Fatal(err)
				}
				other, err := maskValueOf(t, e, rules, &plain, db+".users.email", emails[:1])
				if err != nil || other[0] == got[0] {
					t.Errorf("without the context: %q (%v), with it %q", other, err, got[0])
				}
			}
		})
	}
}

// dumpRecord returns the record of the row with the given id (the first column)
// from the text of the dump: one record per line, starting with "(id,".
func dumpRecord(dumped string, id int) string {
	prefix := "(" + strconv.Itoa(id) + ","
	for _, line := range strings.Split(dumped, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// skipOrFail skips a check that needs a privilege the server of the test does
// not give, but fails it in CI (CI is set), where a skipped check would hide a
// missing acceptance test.
func skipOrFail(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// mask-value reads the catalog and nothing else: no statement of the run reads
// the rows of the table (B-200).
func TestMaskValueReadsNoRow(t *testing.T) {
	e := newEnv(t)
	salt, err := mask.LoadSalt("", func(string) string { return maskValueSalt })
	if err != nil {
		t.Fatal(err)
	}
	db, rules, emails, _ := maskValueSetup(t, e, &salt)
	ctx := context.Background()
	var oldOutput string
	if err := e.admin.QueryRowContext(ctx, "SELECT @@GLOBAL.log_output").Scan(&oldOutput); err != nil {
		skipOrFail(t, "the general log cannot be read here: %v", err)
	}
	if _, err := e.admin.ExecContext(ctx, "SET GLOBAL log_output = 'TABLE'"); err != nil {
		skipOrFail(t, "the general log cannot be sent to a table here: %v", err)
	}
	t.Cleanup(func() {
		_, _ = e.admin.ExecContext(ctx, "SET GLOBAL general_log = 'OFF'")
		_, _ = e.admin.ExecContext(ctx, "SET GLOBAL log_output = '"+oldOutput+"'")
	})
	if _, err := e.admin.ExecContext(ctx, "SET GLOBAL general_log = 'ON'"); err != nil {
		skipOrFail(t, "the general log cannot be turned on here: %v", err)
	}
	if _, err := maskValueOf(t, e, rules, &salt, db+".users.email", emails); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin.ExecContext(ctx, "SET GLOBAL general_log = 'OFF'"); err != nil {
		t.Fatal(err)
	}
	rows, err := e.admin.QueryContext(ctx, "SELECT CONVERT(argument USING utf8mb4) FROM mysql.general_log WHERE command_type = 'Query'")
	if err != nil {
		skipOrFail(t, "mysql.general_log cannot be read here: %v", err)
	}
	defer func() { _ = rows.Close() }()
	// A statement that reads the rows of the table, in any shape: FROM or JOIN
	// followed by `db`.`users` (or users alone, with the database
	// selected), in a subquery too. The catalog's statements name the table in a
	// string, not as a table.
	fromTable := regexp.MustCompile("(?is)\\b(from|join)\\s+(`?" + regexp.QuoteMeta(db) + "`?\\.)?`?users`?(\\s|$|,|\\))")
	seen := 0
	for rows.Next() {
		var stmt string
		if err := rows.Scan(&stmt); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stmt, db) {
			continue
		}
		seen++
		if fromTable.MatchString(stmt) {
			t.Errorf("a statement reads the table: %s", stmt)
		}
		if strings.Contains(stmt, "real.example") {
			t.Errorf("a statement holds a value: %s", stmt)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Error("the general log shows no statement of the run: the check proves nothing")
	}
}

// A column that has no rule, one that does not exist, and a value that does not
// fit stop the run with an error that holds no value.
func TestMaskValueRefusals(t *testing.T) {
	e := newEnv(t)
	salt, err := mask.LoadSalt("", func(string) string { return maskValueSalt })
	if err != nil {
		t.Fatal(err)
	}
	db, rules, _, _ := maskValueSetup(t, e, &salt)
	for name, column := range map[string]string{"no rule": db + ".users.id", "no column": db + ".users.nope", "no table": db + ".nope.email"} {
		if _, err := maskValueOf(t, e, rules, &salt, column, []string{"S3CRET"}); err == nil || strings.Contains(err.Error(), "S3CRET") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := maskValueOf(t, e, rules, &salt, db+".users.email", []string{"a@x.example", "\xffS3CRET"}); err == nil ||
		!strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "S3CRET") {
		t.Errorf("not UTF-8: err = %v", err)
	}
}
