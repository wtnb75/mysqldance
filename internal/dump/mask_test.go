package dump

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// maskingRows is fakeRows for a source that applies the mask of the table, as
// source.Snapshot.EachRow does.
type maskingRows struct{ fakeRows }

func (m maskingRows) EachRow(ctx context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	return m.fakeRows.EachRow(ctx, t, func(row []sqlvalue.Value) error {
		if t.Mask != nil {
			if err := t.Mask(row); err != nil {
				return err
			}
		}
		return fn(row)
	})
}

func streamCatalog() mask.Catalog {
	return mask.Catalog{Databases: map[string][]mask.CatalogTable{"d": {{
		Name: "t",
		Columns: []mask.CatalogColumn{
			{Name: "id", TypeName: "INT", ColumnType: "int", DataType: "int"},
			{Name: "s", TypeName: "VARCHAR", ColumnType: "varchar(40)", DataType: "varchar", CharacterSet: "utf8mb4", Nullable: true},
		},
		OrderBy: []string{"id"},
		Indexes: []mask.CatalogIndex{{Name: "PRIMARY", Unique: true, Columns: []string{"id"}}},
	}}}}
}

// writeTable hands the mask of the plan to the reader, so that what the writer
// gets is the masked row, and a table without a rule gets none.
func TestWriteTableAppliesTheMaskPlan(t *testing.T) {
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  d.t.s:\n    use: fixed\n    value: hidden\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := rules.Resolve(streamCatalog(), reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	opt := Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewMySQL(datafile.Options{}), maskPlan: plan}
	st := &stage{dir: dir}
	res, err := writeTable(context.Background(), opt, maskingRows{fakeRows{n: 3}}, naming.NewPlan("d", []string{"t"}), "d", streamTable, st)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.commit(); err != nil {
		t.Fatal(err)
	}
	b := readFiles(t, dir)[res.names[0]]
	if strings.Contains(b, "row ") || strings.Count(b, "'hidden'") != 3 {
		t.Errorf("the writer did not get the masked rows:\n%s", b)
	}

	// The same table without a plan is written as it is read.
	dir = t.TempDir()
	opt = Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewMySQL(datafile.Options{})}
	st = &stage{dir: dir}
	res, err = writeTable(context.Background(), opt, maskingRows{fakeRows{n: 3}}, naming.NewPlan("d", []string{"t"}), "d", streamTable, st)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.commit(); err != nil {
		t.Fatal(err)
	}
	if b := readFiles(t, dir)[res.names[0]]; !strings.Contains(b, "'row 1'") {
		t.Errorf("a run without rules changed the rows:\n%s", b)
	}
}

// capturingRows is fakeRows that keeps the TableInfo it was asked to read.
type capturingRows struct {
	fakeRows
	got *source.TableInfo
}

func (c capturingRows) EachRow(ctx context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	*c.got = t
	return c.fakeRows.EachRow(ctx, t, fn)
}

// writeTable hands the unique checks of the plan to the reader: it compares the
// masked rows on the unique indexes that have a transformed column.
func TestWriteTableHandsTheUniqueChecksToTheReader(t *testing.T) {
	cat := streamCatalog()
	cat.Databases["d"][0].Indexes = append(cat.Databases["d"][0].Indexes, mask.CatalogIndex{Name: "uq_s", Unique: true, Columns: []string{"s"}})
	cat.Databases["d"][0].Columns[1].Collation = "utf8mb4_general_ci"
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  d.t.s:\n    use: hash_keep_shape\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	plan, err := rules.Resolve(cat, reg, &salt)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	opt := Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewMySQL(datafile.Options{}), maskPlan: plan}
	st := &stage{dir: dir}
	var seen source.TableInfo
	if _, err := writeTable(context.Background(), opt, capturingRows{fakeRows{n: 2}, &seen}, naming.NewPlan("d", []string{"t"}), "d", streamTable, st); err != nil {
		t.Fatal(err)
	}
	if err := st.discard(); err != nil {
		t.Fatal(err)
	}
	want := []mask.UniqueCheck{{Index: "uq_s", Columns: []string{"s"}, Positions: []int{1}, Fold: []bool{true}}}
	if !reflect.DeepEqual(seen.Unique, want) {
		t.Errorf("Unique = %+v, want %+v", seen.Unique, want)
	}
}

// A mask that fails fails the table with an error that holds no value.
func TestWriteTableMaskFailure(t *testing.T) {
	reg := mask.NewRegistry()
	if err := reg.Register(mask.Transform{Name: "boom", Build: func(mask.BuildContext) (mask.Func, error) {
		return func(mask.Input) (sqlvalue.Value, error) { return sqlvalue.Value{}, fmt.Errorf("cannot transform") }, nil
	}}); err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  d.t.s:\n    use: boom\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := rules.Resolve(streamCatalog(), reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	opt := Options{OutDir: dir, Log: testLogger(io.Discard), Writer: writer.NewMySQL(datafile.Options{}), maskPlan: plan}
	st := &stage{dir: dir}
	_, err = writeTable(context.Background(), opt, maskingRows{fakeRows{n: 3}}, naming.NewPlan("d", []string{"t"}), "d", streamTable, st)
	if err == nil || !strings.Contains(err.Error(), "cannot transform") || strings.Contains(err.Error(), "row ") {
		t.Fatalf("err = %v", err)
	}
	if err := st.discard(); err != nil {
		t.Fatal(err)
	}
}

// maskTestRules is a rule file for the database db.
func maskTestRules(t *testing.T, db string) *mask.Rules {
	t.Helper()
	src := fmt.Sprintf("version: 1\nrules:\n  %[1]s.users.email:\n    use: fixed\n    value: masked@example.invalid\n"+
		"  %[1]s.users.age:\n    use: nullify\n  %[1]s.logs.msg:\n    use: fixed\n    value: hidden\n", db)
	rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func queryRows(t *testing.T, e *env, query string) []string {
	t.Helper()
	rows, err := e.admin.QueryContext(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		cells := make([]sql.NullString, len(cols))
		dest := make([]any, len(cols))
		for i := range cells {
			dest[i] = &cells[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(cells))
		for i, c := range cells {
			parts[i] = c.String
			if !c.Valid {
				parts[i] = "NULL"
			}
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// With rules, the files hold only the transformed rows, whatever --target
// would do with them, the same bytes come out of every run (twice, with one
// reader and with two, with the sort in memory and through scratch files), and a
// restore changes the columns that have a rule and nothing else.
func TestMaskDump(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(40) NOT NULL, age INT NULL, note VARCHAR(30) NULL)",
		"INSERT INTO users VALUES (1,'alice-RAW@x.test',31,'n1'),(2,'bob-RAW@x.test',NULL,NULL),(3,'carol-RAW@x.test',45,'n3')",
		"CREATE TABLE logs (msg VARCHAR(40), n INT)",
		"INSERT INTO logs VALUES ('zRAW',1),('aRAW',2),('mRAW',3),('aRAW',2)",
	)
	run := func(jobs int, sortMemory int64, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: maskTestRules(t, db), SortMemory: sortMemory, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, 0, mk())
			for _, c := range []struct {
				name       string
				jobs       int
				sortMemory int64
			}{{"again", 1, 0}, {"jobs 2", 2, 0}, {"spilled sort", 1, 1}} {
				got, _ := run(c.jobs, c.sortMemory, mk())
				if !reflect.DeepEqual(got, first) {
					t.Errorf("%s: the files differ from the first run", c.name)
				}
			}
			for file, text := range first {
				if strings.Contains(text, "RAW") || strings.Contains(text, "alice") || strings.Contains(text, "@x.test") {
					t.Errorf("%s holds a raw value", file)
				}
			}
			if strings.Contains(log, "RAW") || strings.Contains(log, "masked@example.invalid") {
				t.Errorf("the log holds a value:\n%s", log)
			}
			if !strings.Contains(strings.Join(slices.Collect(maps.Values(first)), "\n"), "masked@example.invalid") {
				t.Error("the fixed value is not in the output")
			}
		})
	}

	// Restore the MySQL files over the original tables: the masked columns change,
	// everything else stays.
	files, _ := run(1, 0, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	wantUsers := []string{"1|masked@example.invalid|NULL|n1", "2|masked@example.invalid|NULL|NULL", "3|masked@example.invalid|NULL|n3"}
	if got := queryRows(t, e, "SELECT id, email, age, note FROM users ORDER BY id"); !reflect.DeepEqual(got, wantUsers) {
		t.Errorf("users = %v, want %v", got, wantUsers)
	}
	wantLogs := []string{"hidden|1", "hidden|2", "hidden|2", "hidden|3"}
	if got := queryRows(t, e, "SELECT msg, n FROM logs ORDER BY n"); !reflect.DeepEqual(got, wantLogs) {
		t.Errorf("logs = %v, want %v", got, wantLogs)
	}
}

// hash_keep_shape in a dump: the same bytes come out of every run and every
// target, no raw value is in the files or the log, and a restore keeps the
// length in characters and in bytes of every value (a CHAR(n) column still holds
// it), NULL, and the empty string.
func TestMaskDumpHashKeepShape(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE people (id INT PRIMARY KEY, name VARCHAR(30) CHARACTER SET utf8mb4 NULL, code CHAR(8) CHARACTER SET utf8mb4 NULL)",
		"INSERT INTO people VALUES (1,'Alice-RAW@x.test','AB-12'),(2,'山田太郎のRAW😀','カナ'),(3,NULL,''),(4,'','12345678'),(5,'Alice-RAW@x.test','AB-12')",
	)
	const lengths = "SELECT id, CHAR_LENGTH(name), LENGTH(name), CHAR_LENGTH(code), LENGTH(code), name IS NULL, code IS NULL FROM people ORDER BY id"
	want := queryRows(t, e, lengths)
	before := queryRows(t, e, "SELECT id, name, code FROM people ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.people.name:\n    use: hash_keep_shape\n  %[1]s.people.code:\n    use: hash_keep_shape\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, mk())
			if got, _ := run(1, mk()); !reflect.DeepEqual(got, first) {
				t.Error("two runs differ")
			}
			if got, _ := run(2, mk()); !reflect.DeepEqual(got, first) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range first {
				for _, raw := range []string{"RAW", "Alice", "山田", "AB-12", "12345678"} {
					if strings.Contains(text, raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
			}
			if strings.Contains(log, "RAW") || strings.Contains(log, "Alice") {
				t.Errorf("the log holds a value:\n%s", log)
			}
		})
	}

	files, _ := run(1, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, lengths); !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %v, want %v", got, want)
	}
	after := queryRows(t, e, "SELECT id, name, code FROM people ORDER BY id")
	if reflect.DeepEqual(after, before) {
		t.Error("the values did not change")
	}
	// The same value gives the same value, in a column and across columns.
	var sameFirst, sameFifth string
	for _, r := range queryRows(t, e, "SELECT id, name FROM people WHERE id IN (1,5) ORDER BY id") {
		if strings.HasPrefix(r, "1|") {
			sameFirst = r[2:]
		} else {
			sameFifth = r[2:]
		}
	}
	if sameFirst == "" || sameFirst != sameFifth {
		t.Errorf("rows 1 and 5 hold one value, but got %q and %q", sameFirst, sameFifth)
	}
}

// hash_email in a dump (B-185): every target gets the same bytes in every run,
// no raw address is in the files or the log, and a restore keeps the length in
// bytes of every value (a VARCHAR(n) column still holds it), the host of the rule,
// NULL, and the empty string. One address gives one output in two columns.
func TestMaskDumpHashEmail(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE people (id INT PRIMARY KEY, mail VARCHAR(40) CHARACTER SET utf8mb4 NULL, alt VARCHAR(40) CHARACTER SET utf8mb4 NULL)",
		"INSERT INTO people VALUES (1,'alice-RAW@corp.example.org','alice-RAW@corp.example.org'),(2,'山田太郎RAW@x.example.co.jp','山田太郎RAW@x.example.co.jp'),(3,NULL,''),(4,'','bob-RAW@corp.example.org'),(5,'alice-RAW@corp.example.org','a@b@corp.example.org')",
	)
	const lengths = "SELECT id, LENGTH(mail), LENGTH(alt), mail IS NULL, alt IS NULL FROM people ORDER BY id"
	want := queryRows(t, e, lengths)
	before := queryRows(t, e, "SELECT id, mail, alt FROM people ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.people.mail:\n    use: hash_email\n  %[1]s.people.alt:\n    use: hash_email\n    host: t.example.invalid\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, mk())
			if got, _ := run(1, mk()); !reflect.DeepEqual(got, first) {
				t.Error("two runs differ")
			}
			if got, _ := run(2, mk()); !reflect.DeepEqual(got, first) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range first {
				for _, raw := range []string{"RAW", "alice", "山田", "corp.example"} {
					if strings.Contains(text, raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
			}
			if strings.Contains(log, "RAW") || strings.Contains(log, "alice") {
				t.Errorf("the log holds a value:\n%s", log)
			}
		})
	}

	files, _ := run(1, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, lengths); !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %v, want %v", got, want)
	}
	if after := queryRows(t, e, "SELECT id, mail, alt FROM people ORDER BY id"); reflect.DeepEqual(after, before) {
		t.Error("the values did not change")
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE mail LIKE '%@example.invalid' AND alt LIKE '%@t.example.invalid'"); !reflect.DeepEqual(got, []string{"3"}) {
		t.Errorf("rows with both hosts = %v, want 3 (ids 1, 2 and 5)", got)
	}
	// The same address gives the same output (rows 1 and 5 hold one address in mail).
	var one, five string
	for _, r := range queryRows(t, e, "SELECT id, mail FROM people WHERE id IN (1,5) ORDER BY id") {
		if strings.HasPrefix(r, "1|") {
			one = r[2:]
		} else {
			five = r[2:]
		}
	}
	if one == "" || one != five {
		t.Errorf("rows 1 and 5 hold one address, but got %q and %q", one, five)
	}
}

// hash_keep_part in a dump (B-174): every target gets the same bytes in every
// run, the replaced part is gone from the files, and a restore keeps the length
// in bytes of every value (a CHAR(n) / VARCHAR(n) column still holds it), keeps
// the part the rule says, and changes only the transformed columns.
func TestMaskDumpHashKeepPart(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE cards (id INT PRIMARY KEY, card VARCHAR(24) CHARACTER SET utf8mb4 NULL, mail VARCHAR(40) CHARACTER SET utf8mb4 NULL, fix CHAR(8) CHARACTER SET utf8mb4 NULL, plain VARCHAR(10) NULL)",
		"INSERT INTO cards VALUES (1,'4111-1111-1111-5678','alice-RAW@corp.example.org','12345678','p1'),(2,'4111-1111-1111-9999','山田太郎RAW@x.example.co.jp','123','p2'),(3,NULL,NULL,NULL,NULL),(4,'12','bob-RAW@corp.example.org','','p4')",
	)
	const lengths = "SELECT id, LENGTH(card), LENGTH(mail), LENGTH(fix), card IS NULL FROM cards ORDER BY id"
	want := queryRows(t, e, lengths)
	plainBefore := queryRows(t, e, "SELECT id, plain FROM cards ORDER BY id")
	before := queryRows(t, e, "SELECT id, card, mail, fix FROM cards ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.cards.card:\n    use: hash_keep_part\n    keep_last: 4\n  %[1]s.cards.mail:\n    use: hash_keep_part\n    keep_domain: true\n  %[1]s.cards.fix:\n    use: hash_keep_part\n    keep_first: 2\n    keep_last: 2\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, mk())
			if got, _ := run(1, mk()); !reflect.DeepEqual(got, first) {
				t.Error("two runs differ")
			}
			if got, _ := run(2, mk()); !reflect.DeepEqual(got, first) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range first {
				for _, raw := range []string{"RAW", "alice", "山田", "4111-1111"} {
					if strings.Contains(text, raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
			}
			if strings.Contains(log, "RAW") || strings.Contains(log, "4111") {
				t.Errorf("the log holds a value:\n%s", log)
			}
		})
	}

	files, _ := run(1, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, lengths); !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %v, want %v", got, want)
	}
	if got := queryRows(t, e, "SELECT id, plain FROM cards ORDER BY id"); !reflect.DeepEqual(got, plainBefore) {
		t.Errorf("a column without a rule changed: %v, want %v", got, plainBefore)
	}
	if after := queryRows(t, e, "SELECT id, card, mail, fix FROM cards ORDER BY id"); reflect.DeepEqual(after, before) {
		t.Error("the values did not change")
	}
	if got := queryRows(t, e, "SELECT id FROM cards WHERE (id=1 AND RIGHT(card,4)='5678' AND mail LIKE '%@corp.example.org' AND LEFT(fix,2)='12' AND RIGHT(fix,2)='78') OR (id=2 AND RIGHT(card,4)='9999' AND mail LIKE '%@x.example.co.jp') ORDER BY id"); !reflect.DeepEqual(got, []string{"1", "2"}) {
		t.Errorf("the kept parts are not as written: %v", got)
	}
	// A value with no more characters than the kept parts is replaced whole.
	if got := queryRows(t, e, "SELECT COUNT(*) FROM cards WHERE (id=2 AND fix='123') OR (id=4 AND card='12')"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("a short value passed through: %v", got)
	}
}

// shift_number in a dump (B-173): every target gets the same bytes in every run,
// no raw value is in the files, and a restore changes only the transformed
// columns: the values stay within percent of the old ones, 0 and NULL stay, and
// one value gives one output in two columns.
func TestMaskDumpShiftNumber(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE prices (id INT PRIMARY KEY, qty INT NULL, amount DECIMAL(12,2) NULL, ratio DOUBLE NULL, plain INT NULL, qty2 INT NULL)",
		"INSERT INTO prices VALUES (1,1000,1234567.89,1500.5,7,1000),(2,0,0.00,0,8,0),(3,NULL,NULL,NULL,NULL,NULL),(4,-2000,-999.99,-3.25,9,-2000),(5,1000,50.10,1500.5,10,1000)",
	)
	plainBefore := queryRows(t, e, "SELECT id, plain FROM prices ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.prices.qty:\n    use: shift_number\n    percent: 10\n  %[1]s.prices.qty2:\n    use: shift_number\n    percent: 10\n  %[1]s.prices.amount:\n    use: shift_number\n    percent: 5\n  %[1]s.prices.ratio:\n    use: shift_number\n    percent: 20.5\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, mk())
			if got, _ := run(1, mk()); !reflect.DeepEqual(got, first) {
				t.Error("two runs differ")
			}
			if got, _ := run(2, mk()); !reflect.DeepEqual(got, first) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range first {
				for _, raw := range []string{"1234567.89", "1500.5", "-999.99"} {
					if strings.Contains(text, raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
			}
			if strings.Contains(log, "1234567") {
				t.Errorf("the log holds a value:\n%s", log)
			}
		})
	}

	files, _ := run(1, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, "SELECT id, plain FROM prices ORDER BY id"); !reflect.DeepEqual(got, plainBefore) {
		t.Errorf("a column without a rule changed: %v, want %v", got, plainBefore)
	}
	// Every result is within the percent of its rule (qty 10%, amount 5%, ratio 20.5%).
	if got := queryRows(t, e, "SELECT COUNT(*) FROM prices WHERE (id=1 AND qty BETWEEN 900 AND 1100) OR (id=4 AND qty BETWEEN -2200 AND -1800) OR (id=5 AND qty BETWEEN 900 AND 1100) OR (id=2 AND qty=0) OR (id=3 AND qty IS NULL)"); !reflect.DeepEqual(got, []string{"5"}) {
		t.Errorf("qty is not within 10%% of the old value: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM prices WHERE (id=1 AND amount BETWEEN 1172839.50 AND 1296295.38) OR (id=2 AND amount=0) OR (id=3 AND amount IS NULL) OR (id=4 AND amount BETWEEN -1049.99 AND -949.99) OR (id=5 AND amount BETWEEN 47.59 AND 52.60)"); !reflect.DeepEqual(got, []string{"5"}) {
		t.Errorf("amount is not within 5%% of the old value: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM prices WHERE (id=1 AND ratio BETWEEN 1192 AND 1809) OR (id=2 AND ratio=0) OR (id=3 AND ratio IS NULL) OR (id=4 AND ratio BETWEEN -3.92 AND -2.58) OR (id=5 AND ratio BETWEEN 1192 AND 1809)"); !reflect.DeepEqual(got, []string{"5"}) {
		t.Errorf("ratio is not within 20.5%% of the old value: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM prices WHERE qty <> qty2 OR (qty IS NULL) <> (qty2 IS NULL)"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("one value gave two outputs in two columns: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM prices WHERE (id=1 AND qty=1000 AND amount=1234567.89) OR (id=4 AND qty=-2000)"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("a value did not change: %v", got)
	}
	if got := queryRows(t, e, "SELECT (SELECT qty FROM prices WHERE id=1) = (SELECT qty FROM prices WHERE id=5)"); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("rows 1 and 5 hold one value, but got different outputs: %v", got)
	}
}

// shift_date in a dump (B-257): every target gets the same bytes in every run,
// a restore changes only the shifted columns and the rule of the by column, the
// time and the values without a rule stay, the same by value shifts a date by
// the same number of days in every column and table, and NULL by or date stays.
func TestMaskDumpShiftDate(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE people (id INT PRIMARY KEY, grp VARCHAR(20) NULL, born DATE NULL, otherday DATE NULL, seen DATETIME NULL, plain DATE NULL)",
		"INSERT INTO people VALUES"+
			" (1,'g1','2024-01-10','2024-06-15','2024-01-10 12:34:56','2024-01-10'),"+
			" (2,'g1','2024-05-17','2024-05-17','2024-05-17 01:02:03','2024-05-18'),"+
			" (3,'g2','2024-02-29','2024-08-01','2024-02-29 23:59:59','2024-02-29'),"+
			" (4,NULL,'2024-03-05','2024-03-05','2024-03-05 06:07:08','2024-03-05'),"+
			" (5,NULL,NULL,NULL,NULL,'2024-04-04')",
		"CREATE TABLE other (id INT PRIMARY KEY, grp VARCHAR(20) NULL, d DATE NULL)",
		"INSERT INTO other VALUES (1,'g1','2024-05-17'),(2,'g2','2024-02-29'),(3,NULL,'2024-03-05')",
	)
	plainBefore := queryRows(t, e, "SELECT id, plain FROM people ORDER BY id")
	before := queryRows(t, e, "SELECT id, born, otherday, seen FROM people ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil,
		"version: 1\nrules:\n"+
			"  %[1]s.people.born:\n    use: shift_date\n    days: 30\n    by: grp\n"+
			"  %[1]s.people.otherday:\n    use: shift_date\n    days: 30\n    by: grp\n"+
			"  %[1]s.people.seen:\n    use: shift_date\n    days: 30\n    by: grp\n"+
			"  %[1]s.other.d:\n    use: shift_date\n    days: 30\n    by: grp\n"+
			"  %[1]s.people.grp:\n    use: fixed\n    value: masked-grp\n"+
			"  %[1]s.other.grp:\n    use: fixed\n    value: masked-grp\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, error) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			return nil, err
		}
		return readFiles(t, dir), nil
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, err := run(1, mk())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			for _, jobs := range []int{1, 2} {
				got, err := run(jobs, mk())
				if err != nil {
					t.Fatalf("jobs %d: %v", jobs, err)
				}
				if !reflect.DeepEqual(got, first) {
					t.Errorf("--jobs %d differs from the first run", jobs)
				}
			}
		})
	}
	files, err := run(1, writer.NewMySQL(datafile.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, "SELECT id, plain FROM people ORDER BY id"); !reflect.DeepEqual(got, plainBefore) {
		t.Errorf("a column without a rule changed: %v, want %v", got, plainBefore)
	}
	if got := queryRows(t, e, "SELECT id, born, otherday, seen FROM people ORDER BY id"); reflect.DeepEqual(got, before) {
		t.Error("the shifted values did not change")
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE"+
		" (born IS NOT NULL AND ABS(DATEDIFF(born, CASE id WHEN 1 THEN '2024-01-10' WHEN 2 THEN '2024-05-17' WHEN 3 THEN '2024-02-29' WHEN 4 THEN '2024-03-05' END)) > 30)"+
		" OR (otherday IS NOT NULL AND ABS(DATEDIFF(otherday, CASE id WHEN 1 THEN '2024-06-15' WHEN 2 THEN '2024-05-17' WHEN 3 THEN '2024-08-01' WHEN 4 THEN '2024-03-05' END)) > 30)"+
		" OR (seen IS NOT NULL AND ABS(DATEDIFF(seen, CASE id WHEN 1 THEN '2024-01-10' WHEN 2 THEN '2024-05-17' WHEN 3 THEN '2024-02-29' WHEN 4 THEN '2024-03-05' END)) > 30)"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("a shifted value is farther than 30 days: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE id=2 AND born=otherday"); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("one date in two columns with the same by value shifted differently: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people p JOIN other o ON o.id=1 WHERE p.id=2 AND p.born=o.d"); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("one date in two tables with the same by value shifted differently: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE seen IS NOT NULL AND TIME(seen) <> CASE id WHEN 1 THEN '12:34:56' WHEN 2 THEN '01:02:03' WHEN 3 THEN '23:59:59' WHEN 4 THEN '06:07:08' END"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("the time of a datetime changed: %v", got)
	}
	if got := queryRows(t, e, "SELECT DISTINCT grp FROM people WHERE grp IS NOT NULL"); !reflect.DeepEqual(got, []string{"masked-grp"}) {
		t.Errorf("the by column was not masked: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE id=5 AND born IS NULL AND otherday IS NULL AND seen IS NULL"); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("NULL dates changed: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE id=5 OR (id IN (1,2,3,4) AND born IS NOT NULL)"); !reflect.DeepEqual(got, []string{"5"}) {
		t.Errorf("rows are missing or a date became NULL: %v", got)
	}
}

// generalize_date, bucket and keep_prefix in a dump (B-198): the files restore, the
// values are cut as the rules say, a collision on a UNIQUE index stops the dump
// (with every --jobs, without a value in the error), and a parent and child column
// with the same rule keep their foreign key.
func TestMaskDumpGeneralize(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// MySQL 5.5 has no fractional seconds; they are not what this test checks.
	seenType, seen1, seen3 := "DATETIME(3)", "2026-05-17 12:34:56.789", "2025-01-02 03:04:05.006"
	if e.isMySQL55(t) {
		seenType, seen1, seen3 = "DATETIME", "2026-05-17 12:34:56", "2025-01-02 03:04:05"
	}
	e.exec(t,
		"CREATE TABLE people (id INT PRIMARY KEY, born DATE NULL, seen "+seenType+" NULL, age INT NULL, price DECIMAL(10,2) NULL, zip VARCHAR(20) NULL, plain INT NULL)",
		"INSERT INTO people VALUES (1,'1990-05-17','"+seen1+"',37,1234.56,'123-4567',1),(2,NULL,NULL,NULL,NULL,NULL,2),(3,'1985-12-31','"+seen3+"',-1,-0.01,'987-6543',3)",
		"CREATE TABLE codes (id INT PRIMARY KEY, code INT NOT NULL, UNIQUE KEY uq_code (code))",
		"INSERT INTO codes VALUES (1,11),(2,19),(3,25)",
		"CREATE TABLE pdates (id INT PRIMARY KEY, d DATE NOT NULL, UNIQUE KEY uq_d (d))",
		"CREATE TABLE cdates (id INT PRIMARY KEY, d DATE NULL, KEY ix_d (d), CONSTRAINT fk_d FOREIGN KEY (d) REFERENCES pdates (d))",
		"INSERT INTO pdates VALUES (1,'2026-05-17'),(2,'2026-06-20'),(3,'2026-07-01')",
		"INSERT INTO cdates VALUES (1,'2026-05-17'),(2,'2026-06-20'),(3,NULL)",
	)
	plainBefore := queryRows(t, e, "SELECT id, plain FROM people ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	parse := func(src string) *mask.Rules {
		t.Helper()
		rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n"+src, db), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	run := func(jobs int, rules *mask.Rules, tgt writer.Writer, skip ...string) (string, error) {
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var ex []string
		for _, s := range skip {
			ex = append(ex, db+"."+s)
		}
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: &salt, Writer: tgt, ExcludeTables: ex}
		return dir, Run(context.Background(), opt)
	}
	good := parse("  %[1]s.people.born:\n    use: generalize_date\n    unit: month\n  %[1]s.people.seen:\n    use: generalize_date\n    unit: day\n  %[1]s.people.age:\n    use: bucket\n    size: 10\n  %[1]s.people.price:\n    use: bucket\n    size: 0.5\n  %[1]s.people.zip:\n    use: keep_prefix\n    n: 3\n  %[1]s.pdates.d:\n    use: generalize_date\n    unit: month\n  %[1]s.cdates.d:\n    use: generalize_date\n    unit: month\n")
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			dir1, err := run(1, good, mk(), "codes")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			dir2, err := run(2, good, mk(), "codes")
			if err != nil {
				t.Fatalf("Run --jobs 2: %v", err)
			}
			if !reflect.DeepEqual(readFiles(t, dir1), readFiles(t, dir2)) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range readFiles(t, dir1) {
				for _, raw := range []string{"1990-05-17", "12:34:56", "1234.56", "123-4567"} {
					if strings.Contains(text, raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
			}
		})
	}
	dir, err := run(1, good, writer.NewMySQL(datafile.Options{}), "codes")
	if err != nil {
		t.Fatal(err)
	}
	e.restore(t, dir)
	if got := queryRows(t, e, "SELECT id, plain FROM people ORDER BY id"); !reflect.DeepEqual(got, plainBefore) {
		t.Errorf("a column without a rule changed: %v, want %v", got, plainBefore)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM people WHERE (id=1 AND born='1990-05-01' AND seen='2026-05-17 00:00:00.000' AND age=30 AND price=1234.50 AND zip LIKE '123-%' AND zip<>'123-4567' AND CHAR_LENGTH(zip)=8) OR (id=2 AND born IS NULL AND seen IS NULL AND age IS NULL AND price IS NULL AND zip IS NULL) OR (id=3 AND born='1985-12-01' AND seen='2025-01-02 00:00:00.000' AND age=-10 AND price=-0.50 AND zip LIKE '987-%' AND CHAR_LENGTH(zip)=8)"); !reflect.DeepEqual(got, []string{"3"}) {
		t.Errorf("a value was not cut as the rule says: %v", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM cdates c JOIN pdates p ON p.d = c.d"); !reflect.DeepEqual(got, []string{"2"}) {
		t.Errorf("the foreign key lost its parents: %v", got)
	}

	collide := parse("  %[1]s.codes.code:\n    use: bucket\n    size: 10\n")
	for _, jobs := range []int{1, 2} {
		_, err := run(jobs, collide, nil, "people", "pdates", "cdates")
		if err == nil {
			t.Fatalf("jobs %d: a collision did not stop the dump", jobs)
		}
		for _, want := range []string{db, "codes", `unique index "uq_code"`, "`code`"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("jobs %d: the error lacks %q:\n%v", jobs, want, err)
			}
		}
	}
	if _, err := run(1, parse("  %[1]s.pdates.d:\n    use: generalize_date\n    unit: month\n"), nil, "codes", "people"); err == nil {
		t.Error("a parent column without the rule on its child was accepted")
	}
}

// A rule per JSON path (B-169) changes only the values the paths reach: in the
// files of every target, the same bytes come out of every run (twice, with one
// reader and with two), the files hold no raw value of a path, and a restore
// leaves the rest of the document as it was (and the documents the paths do not
// reach).
func TestMaskDumpJSONPaths(t *testing.T) {
	e := newEnv(t)
	// The test is about JSON documents: nothing is left of it without the JSON
	// type, which MySQL 5.5 and 5.6 do not have, so it skips there.
	e.skipBeforeMySQL57(t, "JSON type, which this fixture has")
	if e.isMariaDB(t) {
		t.Skip("the queries use MySQL's ->>; TestMaskDumpJSONPathsMariaDB is the MariaDB version")
	}
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE profiles (id INT PRIMARY KEY, doc JSON NULL)",
		`INSERT INTO profiles VALUES
		 (1,'{"profile":{"email":"alice-RAW@x.test","age":31},"phones":["090-RAW-1","03-RAW-2"],"big":9007199254740993,"tags":["a","b"]}'),
		 (2,'{"profile":{"email":"bob-RAW@x.test"},"phones":[]}'),
		 (3,'{"other":1}'),
		 (4,NULL),
		 (5,'{"profile":{"email":"alice-RAW@x.test"},"phones":["090-RAW-1"]}')`,
	)
	const rest = "SELECT id, JSON_REMOVE(doc, '$.profile.email', '$.phones') FROM profiles ORDER BY id"
	wantRest := queryRows(t, e, rest)
	before := queryRows(t, e, "SELECT id, doc->>'$.profile.email', doc->>'$.phones[0]' FROM profiles ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %s.profiles.doc:\n    paths:\n      $.profile.email:\n        use: hash_keep_shape\n      $.phones[*]:\n        use: hash_keep_shape\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, mk())
			if got, _ := run(1, mk()); !reflect.DeepEqual(got, first) {
				t.Error("two runs differ")
			}
			if got, _ := run(2, mk()); !reflect.DeepEqual(got, first) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range first {
				for _, raw := range []string{"alice-RAW", "bob-RAW", "090-RAW", "03-RAW"} {
					if strings.Contains(text, raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
				// The server keeps an integer above 2^53 as it is, and so must the rewrite.
				if strings.Contains(file, ".10-data.") && !strings.Contains(text, "9007199254740993") {
					t.Errorf("%s lost the digits of a number it did not mask", file)
				}
			}
			if strings.Contains(log, "RAW") {
				t.Errorf("the log holds a value:\n%s", log)
			}
		})
	}

	files, _ := run(1, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, rest); !reflect.DeepEqual(got, wantRest) {
		t.Errorf("the rest of the documents changed:\n got %v\nwant %v", got, wantRest)
	}
	after := queryRows(t, e, "SELECT id, doc->>'$.profile.email', doc->>'$.phones[0]' FROM profiles ORDER BY id")
	if reflect.DeepEqual(after, before) {
		t.Fatal("the values did not change")
	}
	cell := func(rows []string, id int, field int) string {
		for _, r := range rows {
			if p := strings.Split(r, "|"); p[0] == fmt.Sprint(id) {
				return p[field]
			}
		}
		return ""
	}
	// The same value gives the same value, in two documents.
	if cell(after, 1, 1) == "" || cell(after, 1, 1) != cell(after, 5, 1) || cell(after, 1, 1) == cell(before, 1, 1) {
		t.Errorf("emails of rows 1 and 5: %q and %q (before %q)", cell(after, 1, 1), cell(after, 5, 1), cell(before, 1, 1))
	}
	if cell(after, 3, 1) != "NULL" || cell(after, 4, 1) != "NULL" {
		t.Errorf("a document without the path or NULL changed: %v", after)
	}
}

// MariaDB keeps JSON in a LONGTEXT with a CHECK (json_valid of the column) and
// reports LONGTEXT (B-205): a rule per JSON path works on a column made as JSON
// there, masks only the values the paths reach, and still fails on a column
// that is not JSON by its CHECK (a longtext with no CHECK, a CHECK of more than
// json_valid, the CHECK of the JSON column dropped).
func TestMaskDumpJSONPathsMariaDB(t *testing.T) {
	e := newEnv(t)
	e.requireMariaDB(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE profiles (id INT PRIMARY KEY, doc JSON NULL, memo LONGTEXT NULL,"+
			" mixed LONGTEXT NULL, CHECK (json_valid(mixed) AND LENGTH(mixed) > 0))",
		`INSERT INTO profiles VALUES
		 (1,'{"profile":{"email":"alice-RAW@x.test","age":31},"phones":["090-RAW-1"],"big":9007199254740993}','m','{"a":1}'),
		 (2,'{"profile":{"email":"bob-RAW@x.test"}}',NULL,NULL),
		 (3,NULL,NULL,NULL)`,
	)
	const rest = "SELECT id, JSON_REMOVE(doc, '$.profile.email', '$.phones') FROM profiles ORDER BY id"
	wantRest := queryRows(t, e, rest)
	before := queryRows(t, e, "SELECT id, JSON_VALUE(doc, '$.profile.email') FROM profiles ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	run := func(col string) (map[string]string, error) {
		t.Helper()
		rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %s.profiles.%s:\n    paths:\n      $.profile.email:\n        use: hash_keep_shape\n      $.phones[*]:\n        use: hash_keep_shape\n", db, col), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		var log bytes.Buffer
		opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: writer.NewMySQL(datafile.Options{})}
		if err := Run(context.Background(), opt); err != nil {
			return nil, err
		}
		return readFiles(t, dir), nil
	}
	for _, col := range []string{"memo", "mixed"} {
		if _, err := run(col); err == nil || !strings.Contains(err.Error(), "JSON column") {
			t.Errorf("paths on %s: err = %v, want the error for a column that is not JSON", col, err)
		}
	}
	files, err := run("doc")
	if err != nil {
		t.Fatalf("paths on a JSON column: %v", err)
	}
	dir := t.TempDir()
	for name, text := range files {
		for _, raw := range []string{"alice-RAW", "bob-RAW", "090-RAW"} {
			if strings.Contains(text, raw) {
				t.Errorf("%s holds the raw value %q", name, raw)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, rest); !reflect.DeepEqual(got, wantRest) {
		t.Errorf("the rest of the documents changed:\n got %v\nwant %v", got, wantRest)
	}
	if after := queryRows(t, e, "SELECT id, JSON_VALUE(doc, '$.profile.email') FROM profiles ORDER BY id"); reflect.DeepEqual(after, before) {
		t.Errorf("the values did not change: %v", after)
	}

	// Without its CHECK the column is a plain LONGTEXT: the dump stops, as before.
	e.exec(t, "ALTER TABLE profiles MODIFY doc LONGTEXT NULL")
	if _, err := run("doc"); err == nil || !strings.Contains(err.Error(), "JSON column") {
		t.Errorf("paths on a column whose CHECK was dropped: err = %v", err)
	}
}

// hash_keep_shape on a column of a unique index: a column whose values are far
// apart in a big space restores, and a short column that gives two values one
// output stops the dump with an error that names the index and holds no value.
func TestMaskDumpHashKeepShapeUnique(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE wide (id INT PRIMARY KEY, email VARCHAR(40) NOT NULL, UNIQUE KEY uq_email (email))",
		"INSERT INTO wide VALUES (1,'alice-RAW@x.test'),(2,'Bob-RAW@x.test'),(3,'carol-RAW@x.test')",
	)
	// 100 two-digit values go to a space of 100: two of them meet, surely.
	e.exec(t, "CREATE TABLE narrow (id INT PRIMARY KEY, code VARCHAR(2) NOT NULL, UNIQUE KEY uq_code (code))")
	var values []string
	for i := range 100 {
		values = append(values, fmt.Sprintf("(%d,'%02d')", i+1, i))
	}
	e.exec(t, "INSERT INTO narrow VALUES "+strings.Join(values, ","))

	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	parse := func(tables ...string) *mask.Rules {
		t.Helper()
		var src strings.Builder
		src.WriteString("version: 1\nrules:\n")
		for _, tc := range tables {
			fmt.Fprintf(&src, "  %s.%s:\n    use: hash_keep_shape\n", db, tc)
		}
		rules, err := mask.Parse([]byte(src.String()), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	// run dumps the database without the table named skip.
	run := func(jobs int, rules *mask.Rules, skip string) (string, error) {
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: &salt, ExcludeTables: []string{db + "." + skip}}
		return dir, Run(context.Background(), opt)
	}

	dir, err := run(1, parse("wide.email"), "narrow")
	if err != nil {
		t.Fatalf("a column that does not collide: %v", err)
	}
	e.restore(t, dir)
	if got := queryRows(t, e, "SELECT COUNT(DISTINCT email) FROM wide"); !reflect.DeepEqual(got, []string{"3"}) {
		t.Errorf("distinct emails after the restore = %v", got)
	}

	for _, jobs := range []int{1, 2} {
		_, err = run(jobs, parse("narrow.code"), "wide")
		if err == nil {
			t.Fatalf("jobs %d: a collision did not stop the dump", jobs)
		}
		for _, want := range []string{db, "narrow", `unique index "uq_code"`, "`code`", "rows"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("jobs %d: the error lacks %q:\n%v", jobs, want, err)
			}
		}
		if strings.Contains(err.Error(), "'07'") || strings.Contains(err.Error(), "RAW") {
			t.Errorf("jobs %d: the error holds a value:\n%v", jobs, err)
		}
	}
}

// derive on columns of the primary key (B-231): the rows are written in the order
// of the derived values, the same for any --jobs, the files restore, and derived
// keys that collide stop the dump.
func TestMaskDumpDeriveOnTheKey(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// The original keys are in the reverse of the order of the sources, so the
	// order of the files tells which one was used. In pairs the derived column is
	// made from the other column of the key.
	e.exec(t,
		"CREATE TABLE single (code VARCHAR(20) NOT NULL PRIMARY KEY, src VARCHAR(20) NOT NULL)",
		"INSERT INTO single VALUES ('k1','Charlie'),('k2','Bravo'),('k3','alpha')",
		"CREATE TABLE pairs (code VARCHAR(20) NOT NULL, src VARCHAR(20) NOT NULL, PRIMARY KEY (code, src))",
		"INSERT INTO pairs VALUES ('k1','Charlie'),('k2','Bravo'),('k3','alpha')",
		"CREATE TABLE collide (code VARCHAR(20) NOT NULL PRIMARY KEY, src VARCHAR(20) COLLATE utf8mb4_bin NOT NULL)",
		"INSERT INTO collide VALUES ('k1','Same-RAW'),('k2','same-raw')",
	)
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	// run dumps the database with derive on the code of the tables.
	run := func(jobs int, skip []string, tables ...string) (string, error) {
		t.Helper()
		var src strings.Builder
		src.WriteString("version: 1\nrules:\n")
		for _, tbl := range tables {
			fmt.Fprintf(&src, "  %[1]s.%[2]s.src:\n    use: keep\n  %[1]s.%[2]s.code:\n    use: derive\n    from: src\n    via: [lower]\n", db, tbl)
		}
		rules, err := mask.Parse([]byte(src.String()), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: &salt}
		for _, tbl := range skip {
			opt.ExcludeTables = append(opt.ExcludeTables, db+"."+tbl)
		}
		return dir, Run(context.Background(), opt)
	}

	dir, err := run(1, []string{"collide"}, "single", "pairs")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	first := readFiles(t, dir)
	two, err := run(2, []string{"collide"}, "single", "pairs")
	if err != nil {
		t.Fatalf("Run with --jobs 2: %v", err)
	}
	if !reflect.DeepEqual(readFiles(t, two), first) {
		t.Error("--jobs 2 differs from --jobs 1")
	}
	ordered := 0
	for name, text := range first {
		a, b, c := strings.Index(text, "'alpha','alpha'"), strings.Index(text, "'bravo','Bravo'"), strings.Index(text, "'charlie','Charlie'")
		if a < 0 && b < 0 && c < 0 {
			continue
		}
		ordered++
		if a < 0 || b < a || c < b {
			t.Errorf("%s: the rows are not in the order of the derived key: %d %d %d", name, a, b, c)
		}
	}
	if ordered != 2 {
		t.Errorf("%d files hold the rows, want 2", ordered)
	}
	e.restore(t, dir)
	for _, tbl := range []string{"single", "pairs"} {
		if got := queryRows(t, e, "SELECT COUNT(*) FROM "+tbl+" WHERE BINARY code = BINARY LOWER(src)"); !reflect.DeepEqual(got, []string{"3"}) {
			t.Errorf("%s: derived keys after the restore = %v", tbl, got)
		}
	}

	for _, jobs := range []int{1, 2} {
		_, err := run(jobs, []string{"single", "pairs"}, "collide")
		if err == nil {
			t.Fatalf("jobs %d: a collision did not stop the dump", jobs)
		}
		for _, want := range []string{db, "collide", `unique index "PRIMARY"`, "`code`"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("jobs %d: the error lacks %q:\n%v", jobs, want, err)
			}
		}
		if strings.Contains(strings.ToLower(err.Error()), "same") {
			t.Errorf("jobs %d: the error holds a value:\n%v", jobs, err)
		}
	}
}

// A child column and the UNIQUE parent column it references, given one domain,
// are masked to the same value, so the files restore with the foreign key intact
// (B-170). Without the domain on both sides the dump is refused up front.
func TestMaskDumpDomainKeepsForeignKeys(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (id INT PRIMARY KEY, code VARCHAR(40) NOT NULL, UNIQUE KEY uq_code (code))",
		"CREATE TABLE child (id INT PRIMARY KEY, pcode VARCHAR(40) NULL, KEY ix_pcode (pcode), CONSTRAINT fk_pcode FOREIGN KEY (pcode) REFERENCES parent (code))",
		"INSERT INTO parent VALUES (1,'alpha-RAW-0001'),(2,'bravo-RAW-0002'),(3,'charlie-RAW-0003')",
		"INSERT INTO child VALUES (1,'alpha-RAW-0001'),(2,'alpha-RAW-0001'),(3,'charlie-RAW-0003'),(4,NULL)",
	)
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	parse := func(childDomain string) *mask.Rules {
		t.Helper()
		src := fmt.Sprintf("version: 1\nrules:\n  %[1]s.parent.code:\n    use: hash_keep_shape\n    domain: code\n  %[1]s.child.pcode:\n    use: hash_keep_shape\n%[2]s", db, childDomain)
		rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	run := func(jobs int, rules *mask.Rules) (map[string]string, error) {
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: &salt})
		if err != nil {
			return nil, err
		}
		return readFiles(t, dir), nil
	}

	// One side without the domain is refused before the output directory is touched.
	missing := filepath.Join(t.TempDir(), "new", "out")
	err = Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: missing, Log: testLogger(io.Discard), Mask: parse(""), MaskSalt: &salt})
	if err == nil || !strings.Contains(err.Error(), `foreign key "fk_pcode"`) {
		t.Fatalf("a child without the domain: err = %v", err)
	}
	if exists(t, filepath.Dir(missing)) {
		t.Error("a refused run created the output directory")
	}

	rules := parse("    domain: code\n")
	first, err := run(1, rules)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if again, err := run(1, rules); err != nil || !reflect.DeepEqual(again, first) {
		t.Errorf("two runs differ (err = %v)", err)
	}
	if two, err := run(2, rules); err != nil || !reflect.DeepEqual(two, first) {
		t.Errorf("--jobs 2 differs from --jobs 1 (err = %v)", err)
	}
	dir := t.TempDir()
	for name, text := range first {
		if strings.Contains(text, "RAW") {
			t.Errorf("%s holds a raw value", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, "SELECT COUNT(*) FROM child c JOIN parent p ON c.pcode = p.code"); !reflect.DeepEqual(got, []string{"3"}) {
		t.Errorf("children that find their parent = %v, want 3", got)
	}
	if got := queryRows(t, e, "SELECT COUNT(*) FROM parent WHERE code LIKE '%RAW%'"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Errorf("a parent value was not masked: %v", got)
	}
}

// A wrong rule fails the run before the output directory is touched, and every
// wrong rule is reported at once.
func TestMaskRulesAreCheckedBeforeTheOutputDirectory(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (id INT PRIMARY KEY, name VARCHAR(10) NOT NULL)",
		"CREATE TABLE child (id INT PRIMARY KEY, pid INT NOT NULL, code VARCHAR(10) NOT NULL, UNIQUE KEY uq (code), FOREIGN KEY (pid) REFERENCES parent (id))",
	)
	src := fmt.Sprintf("version: 1\nrules:\n"+
		"  %[1]s.parent.id:\n    use: nullify\n"+ // referenced by child
		"  %[1]s.child.id:\n    use: fixed\n    value: 1\n"+ // the primary key
		"  %[1]s.child.pid:\n    use: fixed\n    value: 1\n"+ // the child side of a foreign key
		"  %[1]s.child.code:\n    use: fixed\n    value: x\n"+ // a unique index
		"  %[1]s.parent.name:\n    use: fixed\n    value: toolongforvarchar10\n"+ // does not fit
		"  %[1]s.parent.nope:\n    use: nullify\n", db) // no such column
	rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "new", "out")
	err = Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: missing, Mask: rules, Log: testLogger(io.Discard)})
	if err == nil {
		t.Fatal("Run succeeded")
	}
	for _, want := range []string{
		"referenced by a foreign key of table " + db + ".child",
		`column "id" of table "child"`,
		"part of the foreign key", // the server names the key
		`unique index "uq"`,
		"longer than 10 characters",
		`no such column "nope"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
	if exists(t, filepath.Dir(missing)) {
		t.Errorf("%s was created by a failed run", filepath.Dir(missing))
	}
}

// StrictColumns without rules is refused before anything is opened.
func TestStrictColumnsNeedsRules(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "out")
	err := Run(context.Background(), Options{DBs: []string{"d"}, OutDir: missing, StrictColumns: true})
	if err == nil || !strings.Contains(err.Error(), "StrictColumns needs Mask") {
		t.Fatalf("err = %v", err)
	}
	if exists(t, missing) {
		t.Error("the output directory was created")
	}
}

// With --strict-columns every output column needs a decision, the columns
// without one are listed by name, and the output directory is not touched.
// Without it the same rules dump as they always did.
func TestStrictColumns(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// The generated column only checks that it is not asked for a decision. MySQL
	// 5.5 and 5.6 have none, so the table has no such column there and the rest
	// of the test runs as it is.
	gen := ", email_lower VARCHAR(40) AS (LOWER(email)) STORED"
	if e.isMySQLBefore57(t) {
		gen = ""
	}
	e.exec(t,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(40) NOT NULL, note VARCHAR(30) NULL"+gen+")",
		"INSERT INTO users (id, email, note) VALUES (1,'alice-RAW@x.test','n1')",
		"CREATE TABLE logs (msg VARCHAR(40), n INT)",
		"CREATE TABLE skipped (secret VARCHAR(10))",
		"CREATE VIEW v_users AS SELECT id FROM users",
	)
	parse := func(body string) *mask.Rules {
		t.Helper()
		rules, err := mask.Parse([]byte("version: 1\nrules:\n"+strings.ReplaceAll(body, "DB", db)), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	run := func(out string, rules *mask.Rules, strict bool) error {
		return Run(context.Background(), Options{
			Source: e.cfg, DBs: []string{db}, OutDir: out, Mask: rules, StrictColumns: strict,
			ExcludeTables: []string{db + ".skipped"}, Log: testLogger(io.Discard),
		})
	}

	partial := parse("  DB.users.email:\n    use: fixed\n    value: masked@example.invalid\n  DB.users.id:\n    use: keep\n")
	missing := filepath.Join(t.TempDir(), "new", "out")
	err := run(missing, partial, true)
	if err == nil {
		t.Fatal("Run succeeded with undecided columns")
	}
	for _, want := range []string{db + ".users.note", db + ".logs.msg", db + ".logs.n"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %s:\n%v", want, err)
		}
	}
	for _, no := range []string{db + ".users.id", db + ".users.email", "email_lower", "skipped", "v_users", "RAW"} {
		if strings.Contains(err.Error(), no) {
			t.Errorf("the error mentions %q:\n%v", no, err)
		}
	}
	if exists(t, filepath.Dir(missing)) {
		t.Errorf("%s was created by a failed run", filepath.Dir(missing))
	}

	// Without the flag the same rules dump what they name, and nothing else changes.
	dir := t.TempDir()
	if err := run(dir, partial, false); err != nil {
		t.Fatalf("without --strict-columns: %v", err)
	}
	all := ""
	files := readFiles(t, dir)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		all += files[name]
	}
	if strings.Contains(all, "RAW") || !strings.Contains(all, "masked@example.invalid") || !strings.Contains(all, "'n1'") {
		t.Errorf("the rows are not masked as the rules say:\n%s", all)
	}

	// A decision for every column, wildcard included, lets the dump through.
	full := parse("  DB.users.email:\n    use: fixed\n    value: masked@example.invalid\n  DB.users.*:\n    use: keep\n  DB.logs.*:\n    use: keep\n")
	if err := run(t.TempDir(), full, true); err != nil {
		t.Fatalf("every column decided: %v", err)
	}
}

// A rule whose column is NULL in every row is reported as matching no row. The
// run is a warning; with StrictRules it ends with ErrUnusedRules, after the
// dump is written whole. A rule that was used, and a rule of an empty table,
// are not reported.
func TestMaskUsageIsReported(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(40) NOT NULL, note VARCHAR(30) NULL)",
		"INSERT INTO users (id, email, note) VALUES (1,'alice-RAW@x.test',NULL),(2,'bob-RAW@x.test',NULL)",
		"CREATE TABLE empty_t (id INT PRIMARY KEY, memo VARCHAR(30) NULL)",
	)
	rules, err := mask.Parse([]byte("version: 1\nrules:\n"+strings.ReplaceAll(
		"  DB.users.email:\n    use: fixed\n    value: masked@example.invalid\n"+
			"  DB.users.note:\n    use: fixed\n    value: hidden-note\n"+
			"  DB.empty_t.memo:\n    use: fixed\n    value: hidden-memo\n", "DB", db)), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(strict bool) (string, string, error) {
		dir := t.TempDir()
		var log bytes.Buffer
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Mask: rules, StrictRules: strict, Log: testLogger(&log)})
		files := readFiles(t, dir)
		var all strings.Builder
		for _, name := range slices.Sorted(maps.Keys(files)) {
			all.WriteString(files[name])
		}
		return log.String(), all.String(), err
	}
	for _, strict := range []bool{false, true} {
		log, out, err := run(strict)
		if strings.Contains(log, "hidden-") || strings.Contains(log, "RAW") {
			t.Errorf("the log holds a value:\n%s", log)
		}
		var warns []string
		for line := range strings.SplitSeq(log, "\n") {
			if strings.Contains(line, "level=WARN") && strings.Contains(line, "no row") {
				warns = append(warns, line)
			}
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "rule="+db+".users.note") || !strings.Contains(warns[0], "rows_hit=0 table_rows=2") {
			t.Errorf("strict %v: warnings = %q, want only users.note", strict, warns)
		}
		if !strings.Contains(log, "rule="+db+".users.email use=fixed rows_hit=2 table_rows=2") || !strings.Contains(log, "level=INFO msg=\"dump finished\"") {
			t.Errorf("strict %v: the usage of the used rule or the end of the dump is not logged:\n%s", strict, log)
		}
		if strings.Contains(out, "RAW") || strings.Count(out, "masked@example.invalid") != 2 {
			t.Errorf("strict %v: the dump is not written whole:\n%s", strict, out)
		}
		switch {
		case strict && (!errors.Is(err, ErrUnusedRules) || !strings.Contains(err.Error(), db+".users.note")):
			t.Errorf("strict: err = %v, want ErrUnusedRules naming users.note", err)
		case !strict && err != nil:
			t.Errorf("err = %v, want nil", err)
		}
	}
}

// With several databases the rules are checked against all of them, and the
// dump still starts on the first one.
func TestMaskWithSeveralDatabases(t *testing.T) {
	e := newEnv(t)
	db1, db2 := uniqueName(t), uniqueName(t)
	e.createDB(t, db1)
	e.exec(t, "CREATE TABLE a (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO a VALUES (1,'RAW1')")
	e.createDB(t, db2)
	e.exec(t, "CREATE TABLE b (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO b VALUES (1,'RAW2')")
	src := fmt.Sprintf("version: 1\nrules:\n  %s.a.s:\n    use: nullify\n  %s.b.s:\n    use: fixed\n    value: other\n", db1, db2)
	rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db1, db2}, OutDir: dir, Mask: rules, Log: testLogger(io.Discard)}); err != nil {
		t.Fatal(err)
	}
	files := readFiles(t, dir)
	var all string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		all += files[name]
	}
	if strings.Contains(all, "RAW") || !strings.Contains(all, "'other'") || !strings.Contains(all, "NULL") {
		t.Errorf("the rows are not masked as the rules say:\n%s", all)
	}
}

// hash_bytes in a dump (B-189): every target gets the same bytes in every run,
// no raw byte string is in the files, and a restore keeps the length in bytes of
// every BINARY / BLOB value, NULL and the empty value, and changes only the
// transformed column. One value gives one output in two columns (row 4 holds the
// value of its b in its vb too).
func TestMaskDumpHashBytes(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE blobs (id INT PRIMARY KEY, b BLOB NULL, vb VARBINARY(40) NULL, fx BINARY(8) NULL, mb MEDIUMBLOB NULL, plain BLOB NULL)",
		"INSERT INTO blobs VALUES (1,0x52415741424344,0x5241572D31,0x0102030405,REPEAT(0x52,100000),0x01),(2,0x00,'','','',0x02),(3,NULL,NULL,NULL,NULL,NULL),(4,0x52415741424344,0x52415741424344,0xFFFFFFFFFFFFFFFF,REPEAT(0x41,70),0x04)",
	)
	const lengths = "SELECT id, LENGTH(b), LENGTH(vb), LENGTH(fx), LENGTH(mb), b IS NULL, vb IS NULL FROM blobs ORDER BY id"
	want := queryRows(t, e, lengths)
	plainBefore := queryRows(t, e, "SELECT id, HEX(plain) FROM blobs ORDER BY id")
	before := queryRows(t, e, "SELECT id, SHA2(b, 256), SHA2(vb, 256), SHA2(fx, 256), SHA2(mb, 256) FROM blobs ORDER BY id")
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.blobs.b:\n    use: hash_bytes\n  %[1]s.blobs.vb:\n    use: hash_bytes\n  %[1]s.blobs.fx:\n    use: hash_bytes\n  %[1]s.blobs.mb:\n    use: hash_bytes\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	run := func(jobs int, tgt writer.Writer) (map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: &salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir), log.String()
	}
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			first, log := run(1, mk())
			if got, _ := run(1, mk()); !reflect.DeepEqual(got, first) {
				t.Error("two runs differ")
			}
			if got, _ := run(2, mk()); !reflect.DeepEqual(got, first) {
				t.Error("--jobs 2 differs from --jobs 1")
			}
			for file, text := range first {
				// 0x52415741424344 is "RAWABCD" and 0x5241572D31 is "RAW-1".
				for _, raw := range []string{"52415741424344", "5241572D31", "0102030405"} {
					if strings.Contains(strings.ToUpper(text), raw) {
						t.Errorf("%s holds the raw value %q", file, raw)
					}
				}
			}
			if strings.Contains(log, "RAW") || strings.Contains(strings.ToUpper(log), "52415741424344") {
				t.Errorf("the log holds a value:\n%s", log)
			}
		})
	}

	files, _ := run(1, writer.NewMySQL(datafile.Options{}))
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restore(t, dir)
	if got := queryRows(t, e, lengths); !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %v, want %v", got, want)
	}
	if got := queryRows(t, e, "SELECT id, HEX(plain) FROM blobs ORDER BY id"); !reflect.DeepEqual(got, plainBefore) {
		t.Errorf("a column without a rule changed: %v, want %v", got, plainBefore)
	}
	after := queryRows(t, e, "SELECT id, SHA2(b, 256), SHA2(vb, 256), SHA2(fx, 256), SHA2(mb, 256) FROM blobs ORDER BY id")
	if len(after) != len(before) {
		t.Fatalf("rows = %d, want %d", len(after), len(before))
	}
	// Each transformed column changed on its own (a row with a value, not NULL).
	for _, c := range []struct {
		name string
		col  int
	}{{"b", 1}, {"vb", 2}, {"fx", 3}, {"mb", 4}} {
		if strings.Split(after[0], "|")[c.col] == strings.Split(before[0], "|")[c.col] {
			t.Errorf("row 1: column %s did not change", c.name)
		}
	}
	// Row 2: fx was '' padded to 8 zero bytes in BINARY(8), so it holds a value
	// that is replaced, and keeps its 8 bytes (checked with the lengths above).
	if got := queryRows(t, e, "SELECT HEX(fx) FROM blobs WHERE id = 2"); len(got) != 1 || got[0] == "0000000000000000" {
		t.Errorf("row 2: fx = %v, want 8 bytes other than zeros", got)
	}
	same := queryRows(t, e, "SELECT COUNT(DISTINCT HEX(b)) FROM blobs WHERE id IN (1,4)")
	if len(same) != 1 || same[0] != "1" {
		t.Errorf("rows 1 and 4 hold one value, but got %v", same)
	}
	// ... and in another column: b and vb of row 4 held one value.
	cross := queryRows(t, e, "SELECT HEX(b) = HEX(vb) FROM blobs WHERE id = 4")
	if len(cross) != 1 || cross[0] != "1" {
		t.Errorf("b and vb of row 4 held one value, but got %v", cross)
	}
}

// hash_uuid and hash_ulid in a dump (B-191): a BINARY(16) column is written as a
// hex literal, a restore gives the transformed values, one UUID gives one output
// in a CHAR(36) and a BINARY(16) column, the version and variant stay, and the
// time of a ULID stays only with keep_time.
func TestMaskDumpHashUUIDAndULID(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	const (
		u1 = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		u2 = "017f22e2-79b0-7cc3-98c4-dc0c0c07398f"
	)
	e.exec(t,
		"CREATE TABLE ids (id INT PRIMARY KEY, u CHAR(36) NULL, ub BINARY(16) NULL, l CHAR(26) NULL, lb BINARY(16) NULL, lt CHAR(26) NULL, UNIQUE KEY uq_ub (ub))",
		fmt.Sprintf("INSERT INTO ids VALUES (1,'%[1]s',UNHEX(REPLACE('%[1]s','-','')),'01ARZ3NDEKTSV4RRFFQ69G5FAV',UNHEX('01864B0F0A5EC5D28D3160307B9E6F11'),'01ARZ3NDEKTSV4RRFFQ69G5FAV'),(2,'%[2]s',UNHEX(REPLACE('%[2]s','-','')),'01BX5ZZKBKACTAV9WEVGEMMVRY',UNHEX('01864B0F0A5EC5D28D3160307B9E6F12'),'01BX5ZZKBKACTAV9WEVGEMMVRY'),(3,NULL,NULL,NULL,NULL,NULL),(4,'',NULL,'',NULL,'')", u1, u2),
	)
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef-test-salt" })
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.ids.u:\n    use: hash_uuid\n  %[1]s.ids.ub:\n    use: hash_uuid\n  %[1]s.ids.l:\n    use: hash_ulid\n  %[1]s.ids.lb:\n    use: hash_ulid\n  %[1]s.ids.lt:\n    use: hash_ulid\n    keep_time: true\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(io.Discard), Mask: rules, MaskSalt: &salt, Writer: writer.NewMySQL(datafile.Options{})}
	if err := Run(context.Background(), opt); err != nil {
		t.Fatalf("Run: %v", err)
	}
	files := readFiles(t, dir)
	var all string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		all += files[name]
	}
	if !strings.Contains(all, "0x") {
		t.Errorf("a BINARY(16) column is not a hex literal:\n%s", all)
	}
	for _, raw := range []string{u1, strings.ReplaceAll(u1, "-", ""), u2, strings.ToUpper(strings.ReplaceAll(u2, "-", "")), "01ARZ3NDEKTSV4RRFFQ69G5FAV"[10:], "01864B0F0A5EC5D28D3160307B9E6F11"[12:]} {
		if raw == "01ARZ3NDEKTSV4RRFFQ69G5FAV"[10:] && strings.Contains(all, raw) {
			t.Errorf("the files hold the random part of a ULID: %s", raw)
		}
		if raw != "01ARZ3NDEKTSV4RRFFQ69G5FAV"[10:] && strings.Contains(strings.ToLower(all), strings.ToLower(raw)) {
			t.Errorf("the files hold the raw value %s", raw)
		}
	}
	e.restore(t, dir)
	rows := queryRows(t, e, "SELECT id, u, HEX(ub), l, HEX(lb), lt, ub IS NULL FROM ids ORDER BY id")
	if len(rows) != 4 {
		t.Fatalf("rows = %v", rows)
	}
	for i, in := range []string{u1, u2} {
		f := strings.Split(rows[i], "|")
		u, ub, l, lb, lt := f[1], f[2], f[3], f[4], f[5]
		if u == in || len(u) != 36 || u[14] != in[14] {
			t.Errorf("row %d: u = %s (was %s)", i+1, u, in)
		}
		if strings.ToUpper(strings.ReplaceAll(u, "-", "")) != ub {
			t.Errorf("row %d: ub = %s, u = %s: one UUID must give one output", i+1, ub, u)
		}
		if ub[12] != strings.ToUpper(in)[14] {
			t.Errorf("row %d: the version of ub changed: %s", i+1, ub)
		}
		if len(l) != 26 || l[0] > '7' || len(lb) != 32 {
			t.Errorf("row %d: l = %s, lb = %s", i+1, l, lb)
		}
		if lt[:10] != []string{"01ARZ3NDEK", "01BX5ZZKBK"}[i] || lt[10:] == []string{"01ARZ3NDEKTSV4RRFFQ69G5FAV", "01BX5ZZKBKACTAV9WEVGEMMVRY"}[i][10:] {
			t.Errorf("row %d: lt = %s (keep_time)", i+1, lt)
		}
		if l[:10] == lt[:10] {
			t.Errorf("row %d: the time of l is kept: %s", i+1, l)
		}
	}
	if f := strings.Split(rows[2], "|"); f[1] != "NULL" || f[6] != "1" {
		t.Errorf("row 3 = %s", rows[2])
	}
	if f := strings.Split(rows[3], "|"); f[1] != "" || f[3] != "" {
		t.Errorf("row 4 = %s", rows[3])
	}
}
