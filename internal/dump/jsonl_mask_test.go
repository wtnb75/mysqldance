package dump

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/dumpread"
	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/writer"
)

// runJSONLMask runs one masking dump with the given writer and options.
func runJSONLMask(t *testing.T, e *env, db, dir string, w writer.Writer, rules *mask.Rules, salt *mask.Salt,
	ctx string, strictColumns, strictRules, saltGiven bool, jobs int) (string, error) {
	t.Helper()
	cfg := e.cfg
	cfg.Jobs = jobs
	var log bytes.Buffer
	err := Run(context.Background(), Options{
		Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log),
		Mask: rules, MaskSalt: salt, MaskContext: ctx, MaskSaltGiven: saltGiven,
		StrictColumns: strictColumns, StrictRules: strictRules, Writer: w,
	})
	return log.String(), err
}

// tableCell is one value of a row of a dump: nil is NULL.
type tableCell struct {
	val  []byte
	null bool
}

// sqlDumpCells reads the named columns of every row of table from the SQL dump
// in dir, through dumpread.
func sqlDumpCells(t *testing.T, dir, db, table string, cols []string) [][]tableCell {
	t.Helper()
	r, err := dumpread.Open(dir, nil)
	if err != nil {
		t.Fatalf("dumpread.Open: %v", err)
	}
	if err := r.Use(context.Background(), db); err != nil {
		t.Fatalf("dumpread.Use: %v", err)
	}
	var rows [][]tableCell
	err = r.EachCells(context.Background(), table, cols, source.Sample{}, func(cells []sql.RawBytes) error {
		row := make([]tableCell, len(cells))
		for i, c := range cells {
			if c == nil {
				row[i].null = true
				continue
			}
			row[i].val = append([]byte(nil), c...)
		}
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		t.Fatalf("EachCells(%s): %v", table, err)
	}
	return rows
}

// jsonlDumpCells reads the named columns of every row of a JSON Lines data file.
func jsonlDumpCells(t *testing.T, text string, cols []string) [][]tableCell {
	t.Helper()
	var rows [][]tableCell
	for i, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			t.Fatalf("line %d is not a JSON object: %v\n%s", i+1, err, line)
		}
		row := make([]tableCell, len(cols))
		for j, col := range cols {
			v, ok := obj[col]
			if !ok {
				t.Fatalf("line %d has no key %q: %s", i+1, col, line)
			}
			switch x := v.(type) {
			case nil:
				row[j].null = true
			case string:
				row[j].val = []byte(x)
			case json.Number:
				row[j].val = []byte(x.String())
			default:
				t.Fatalf("line %d column %s: unexpected JSON value %T", i+1, col, x)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// sameCells fails when the JSON Lines rows differ from the SQL rows.
func sameCells(t *testing.T, label string, want, got [][]tableCell) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d rows, want %d", label, len(got), len(want))
	}
	for i := range want {
		for j := range want[i] {
			w, g := want[i][j], got[i][j]
			if w.null != g.null || !bytes.Equal(w.val, g.val) {
				t.Errorf("%s row %d column %d: got null=%v %q, want null=%v %q",
					label, i+1, j+1, g.null, g.val, w.null, w.val)
			}
		}
	}
}

// A JSON Lines dump with rules and a salt masks the values to the same values as
// the SQL dump, puts the rules hash and salt fingerprint of the SQL marker line
// in schema.json's masked key, writes no mark in the data files, and gives the
// same bytes on a second run, also with --jobs (B-299).
func TestJSONLMaskedMatchesSQL(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE people (id INT PRIMARY KEY, email VARCHAR(40) NOT NULL, name VARCHAR(30) NULL, age INT NULL)",
		"INSERT INTO people VALUES (1,'alice-RAW@x.test','山田太郎-RAW😀',31),(2,'bob-RAW@x.test',NULL,NULL),(3,'carol-RAW@x.test','',45)",
	)
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %[1]s.people.email:\n    use: fixed\n    value: masked@example.invalid\n"+
		"  %[1]s.people.name:\n    use: hash_keep_shape\n  %[1]s.people.age:\n    use: nullify\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	salt := markDumpSalt(t, markDumpSecret)
	sqlDir, jsonlDir := t.TempDir(), t.TempDir()
	if _, err := runJSONLMask(t, e, db, sqlDir, writer.NewMySQL(datafile.Options{}), rules, salt, "", false, false, false, 1); err != nil {
		t.Fatalf("SQL Run: %v", err)
	}
	if _, err := runJSONLMask(t, e, db, jsonlDir, writer.NewJSONL(datafile.Options{}), rules, salt, "", false, false, false, 1); err != nil {
		t.Fatalf("JSON Lines Run: %v", err)
	}
	sqlFiles := readFiles(t, sqlDir)
	jsonlFiles := readFiles(t, jsonlDir)
	sqlPlan := naming.NewPlan(db, []string{"people"})
	plan := naming.NewPlanWith(db, []string{"people"}, naming.PlanOptions{JSONL: true})

	// The masked values are the ones the SQL dump writes.
	cols := []string{"id", "email", "name", "age"}
	sqlRows := sqlDumpCells(t, sqlDir, db, "people", cols)
	jsonlRows := jsonlDumpCells(t, jsonlFiles[plan.DataFile("people")], cols)
	if len(sqlRows) != 3 {
		t.Fatalf("SQL dump has %d rows, want 3", len(sqlRows))
	}
	sameCells(t, "masked values", sqlRows, jsonlRows)
	for _, text := range []string{sqlFiles[sqlPlan.DataFile("people")], jsonlFiles[plan.DataFile("people")]} {
		if strings.Contains(text, "RAW") || strings.Contains(text, "@x.test") {
			t.Errorf("the data file holds a raw value:\n%s", text)
		}
	}

	// schema.json has the rules and salt of the SQL marker line, and the data
	// files carry no marker at all.
	mark := mask.Marker(rules, salt)
	if !strings.Contains(sqlFiles[sqlPlan.SchemaFile()], mark+"\n") {
		t.Fatalf("the SQL schema file does not hold the marker %q", mark)
	}
	var doc struct {
		Format string `json:"format"`
		Masked *struct {
			Rules string `json:"rules"`
			Salt  string `json:"salt"`
		} `json:"masked"`
	}
	if err := json.Unmarshal([]byte(jsonlFiles[plan.SchemaFile()]), &doc); err != nil {
		t.Fatalf("schema.json: %v\n%s", err, jsonlFiles[plan.SchemaFile()])
	}
	if doc.Format != "mysqldance-jsonl-1" {
		t.Errorf("schema.json format = %q, want mysqldance-jsonl-1", doc.Format)
	}
	if doc.Masked == nil {
		t.Fatalf("schema.json has no masked key:\n%s", jsonlFiles[plan.SchemaFile()])
	}
	if got, want := "rules="+doc.Masked.Rules+" salt="+doc.Masked.Salt, strings.TrimPrefix(mark, mask.MarkerPrefix); got != want {
		t.Errorf("masked = %q, want %q (the SQL marker line)", got, want)
	}
	if data := jsonlFiles[plan.DataFile("people")]; strings.Contains(data, "mysqldance: masked") || strings.Contains(data, `"masked"`) {
		t.Errorf("a JSON Lines data file carries the mark:\n%s", data)
	}
	if !strings.Contains(jsonlFiles[plan.DataFile("people")], "masked@example.invalid") {
		t.Error("the fixed value is not in the JSON Lines data file")
	}

	// The same run gives the same bytes, also with two jobs.
	againDir := t.TempDir()
	if _, err := runJSONLMask(t, e, db, againDir, writer.NewJSONL(datafile.Options{}), rules, salt, "", false, false, false, 2); err != nil {
		t.Fatalf("JSON Lines Run again: %v", err)
	}
	if again := readFiles(t, againDir); !reflect.DeepEqual(again, jsonlFiles) {
		t.Errorf("a second JSON Lines run differs:\n got: %v\nwant: %v", keys(again), keys(jsonlFiles))
	}
}

// @mask: tags in column comments work with JSON Lines as with SQL: their values
// are masked with the salt, and schema.json gets the masked key (B-299).
func TestJSONLMaskTags(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(30) NULL COMMENT '@mask:nullify',"+
			" e VARCHAR(40) COMMENT '@mask:fixed(value=tagged@example.invalid)',"+
			" h VARCHAR(20) COMMENT '@mask:hash_keep_shape')",
		"INSERT INTO t VALUES (1,'raw-secret','raw@x.test','Ab-12')",
	)
	salt := markDumpSalt(t, markDumpSecret)
	dir := t.TempDir()
	if _, err := runJSONLMask(t, e, db, dir, writer.NewJSONL(datafile.Options{}), nil, salt, "", false, false, false, 1); err != nil {
		t.Fatalf("Run: %v", err)
	}
	files := readFiles(t, dir)
	plan := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true})
	var doc struct {
		Masked *struct {
			Rules string `json:"rules"`
			Salt  string `json:"salt"`
		} `json:"masked"`
	}
	if err := json.Unmarshal([]byte(files[plan.SchemaFile()]), &doc); err != nil {
		t.Fatalf("schema.json: %v\n%s", err, files[plan.SchemaFile()])
	}
	if doc.Masked == nil {
		t.Fatalf("schema.json has no masked key:\n%s", files[plan.SchemaFile()])
	}
	if len(doc.Masked.Rules) != 16 {
		t.Errorf("masked rules = %q, want 16 hex digits", doc.Masked.Rules)
	}
	if want := mask.Fingerprint(salt); doc.Masked.Salt != want {
		t.Errorf("masked salt = %q, want %q", doc.Masked.Salt, want)
	}
	data := files[plan.DataFile("t")]
	for _, raw := range []string{"raw-secret", "raw@x.test", "Ab-12"} {
		if strings.Contains(data, raw) {
			t.Errorf("the data file holds the raw value %q:\n%s", raw, data)
		}
	}
	rows := jsonlDumpCells(t, data, []string{"id", "s", "e", "h"})
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if !rows[0][1].null || string(rows[0][2].val) != "tagged@example.invalid" || len(rows[0][3].val) != len("Ab-12") {
		t.Errorf("tag output = %+v", rows[0])
	}
}

// --strict-columns fails the same way with JSON Lines as with SQL, before the
// output directory is touched (B-299).
func TestJSONLStrictColumnsMatchesSQL(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, a VARCHAR(10), b VARCHAR(10))",
		"INSERT INTO t VALUES (1,'x','y')",
	)
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %s.t.a:\n    use: fixed\n    value: hidden\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	_, errSQL := runJSONLMask(t, e, db, t.TempDir(), writer.NewMySQL(datafile.Options{}), rules, nil, "", true, false, false, 1)
	_, errJSONL := runJSONLMask(t, e, db, t.TempDir(), writer.NewJSONL(datafile.Options{}), rules, nil, "", true, false, false, 1)
	if errSQL == nil || errJSONL == nil {
		t.Fatalf("err sql = %v, jsonl = %v; want both to fail", errSQL, errJSONL)
	}
	if errSQL.Error() != errJSONL.Error() {
		t.Errorf("the error differs:\n sql: %v\njsonl: %v", errSQL, errJSONL)
	}
	for _, want := range []string{"--strict-columns", db + ".t.id", db + ".t.b"} {
		if !strings.Contains(errJSONL.Error(), want) {
			t.Errorf("err = %v, want %q", errJSONL, want)
		}
	}
}

// --strict-rules returns the same error after a complete JSON Lines dump as
// after a SQL dump, with the files in place (B-299).
func TestJSONLStrictRulesMatchesSQL(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, a VARCHAR(10) NULL, b VARCHAR(10))",
		"INSERT INTO t VALUES (1,NULL,'x')",
	)
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %s.t.a:\n    use: nullify\n  %s.t.b:\n    use: fixed\n    value: hidden\n", db, db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	sqlDir, jsonlDir := t.TempDir(), t.TempDir()
	_, errSQL := runJSONLMask(t, e, db, sqlDir, writer.NewMySQL(datafile.Options{}), rules, nil, "", false, true, false, 1)
	_, errJSONL := runJSONLMask(t, e, db, jsonlDir, writer.NewJSONL(datafile.Options{}), rules, nil, "", false, true, false, 1)
	if !errors.Is(errSQL, ErrUnusedRules) || !errors.Is(errJSONL, ErrUnusedRules) {
		t.Fatalf("err sql = %v, jsonl = %v; want ErrUnusedRules for both", errSQL, errJSONL)
	}
	if errSQL.Error() != errJSONL.Error() {
		t.Errorf("the error differs:\n sql: %v\njsonl: %v", errSQL, errJSONL)
	}
	files := readFiles(t, jsonlDir)
	plan := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true})
	text := files[plan.SchemaFile()]
	if !strings.Contains(text, `"masked"`) {
		t.Errorf("the schema.json of the complete dump has no masked key:\n%s", text)
	}
	if !strings.Contains(files[plan.DataFile("t")], "hidden") {
		t.Errorf("the data file is not in place:\n%s", files[plan.DataFile("t")])
	}
}

// --mask-context and a salt file give JSON Lines the values and marker of SQL
// (B-299).
func TestJSONLSaltAndContextMatchSQL(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, name VARCHAR(30))",
		"INSERT INTO t VALUES (1,'Alice-RAW'),(2,'山田太郎')",
	)
	rules, err := mask.Parse(fmt.Appendf(nil, "version: 1\nrules:\n  %s.t.name:\n    use: hash_keep_shape\n", db), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	base := markDumpSalt(t, markDumpSecret)
	ctxSalt, err := base.WithContext("staging-a")
	if err != nil {
		t.Fatal(err)
	}
	sqlDir, jsonlDir, plainDir := t.TempDir(), t.TempDir(), t.TempDir()
	if _, err := runJSONLMask(t, e, db, sqlDir, writer.NewMySQL(datafile.Options{}), rules, &ctxSalt, "staging-a", false, false, true, 1); err != nil {
		t.Fatalf("SQL Run: %v", err)
	}
	if _, err := runJSONLMask(t, e, db, jsonlDir, writer.NewJSONL(datafile.Options{}), rules, &ctxSalt, "staging-a", false, false, true, 1); err != nil {
		t.Fatalf("JSON Lines Run: %v", err)
	}
	if _, err := runJSONLMask(t, e, db, plainDir, writer.NewJSONL(datafile.Options{}), rules, base, "", false, false, false, 1); err != nil {
		t.Fatalf("JSON Lines Run without context: %v", err)
	}
	sqlFiles, jsonlFiles, plainFiles := readFiles(t, sqlDir), readFiles(t, jsonlDir), readFiles(t, plainDir)
	sqlPlan := naming.NewPlan(db, []string{"t"})
	plan := naming.NewPlanWith(db, []string{"t"}, naming.PlanOptions{JSONL: true})
	cols := []string{"id", "name"}
	sameCells(t, "context values", sqlDumpCells(t, sqlDir, db, "t", cols), jsonlDumpCells(t, jsonlFiles[plan.DataFile("t")], cols))
	if string(jsonlFiles[plan.DataFile("t")]) == string(plainFiles[plan.DataFile("t")]) {
		t.Error("--mask-context did not change the JSON Lines values")
	}
	// The marker salt fingerprint is that of the context, not the base salt.
	var doc struct {
		Masked struct {
			Rules string `json:"rules"`
			Salt  string `json:"salt"`
		} `json:"masked"`
	}
	if err := json.Unmarshal([]byte(jsonlFiles[plan.SchemaFile()]), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Masked.Salt != mask.Fingerprint(&ctxSalt) || doc.Masked.Salt == mask.Fingerprint(base) {
		t.Errorf("masked salt = %q, want context fingerprint %q", doc.Masked.Salt, mask.Fingerprint(&ctxSalt))
	}
	if !strings.Contains(sqlFiles[sqlPlan.SchemaFile()], mask.Marker(rules, &ctxSalt)) {
		t.Error("the SQL dump does not have the context marker")
	}

	// A salt without rules or tags is refused the same way as with SQL.
	_, errSQL := runJSONLMask(t, e, db, t.TempDir(), writer.NewMySQL(datafile.Options{}), nil, base, "", false, false, true, 1)
	_, errJSONL := runJSONLMask(t, e, db, t.TempDir(), writer.NewJSONL(datafile.Options{}), nil, base, "", false, false, true, 1)
	if errSQL == nil || errJSONL == nil || errSQL.Error() != errJSONL.Error() {
		t.Errorf("salt without rules: sql = %v, jsonl = %v; want the same error", errSQL, errJSONL)
	}
}

// The masked-output warning of JSON Lines appears once when the rules or the
// salt change or after a format switch with a different marker, never for an
// unmasked run or a switch with the same marker (B-299).
func TestJSONLMaskedMarkerWarning(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1,'x')")
	parse := func(comment string) *mask.Rules {
		t.Helper()
		rules, err := mask.Parse([]byte(comment+"version: 1\nrules:\n  "+db+".t.s:\n    use: fixed\n    value: hidden\n"), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	r1, r2 := parse("# one\n"), parse("# two\n")
	salt1 := markDumpSalt(t, markDumpSecret)
	salt2 := markDumpSalt(t, "another-secret-salt-0123")
	const warn = "every row of the output changes"
	run := func(dir, label string, w writer.Writer, rules *mask.Rules, salt *mask.Salt, wantWarn int) {
		t.Helper()
		log, err := runJSONLMask(t, e, db, dir, w, rules, salt, "", false, false, false, 1)
		if err != nil {
			t.Fatalf("%s: Run: %v", label, err)
		}
		if n := strings.Count(log, warn); n != wantWarn {
			t.Errorf("%s: %d warnings, want %d:\n%s", label, n, wantWarn, log)
		}
		if strings.Contains(log, markDumpSecret) || strings.Contains(log, "another-secret-salt-0123") {
			t.Errorf("%s: the log holds a salt:\n%s", label, log)
		}
	}
	mysql := func() writer.Writer { return writer.NewMySQL(datafile.Options{}) }
	jsonl := func() writer.Writer { return writer.NewJSONL(datafile.Options{}) }

	dir := t.TempDir()
	run(dir, "first SQL run", mysql(), r1, salt1, 0)
	run(dir, "switch to JSON Lines with the same mark", jsonl(), r1, salt1, 0)
	run(dir, "switch back to SQL with the same mark", mysql(), r1, salt1, 0)
	run(dir, "switch to JSON Lines with other rules", jsonl(), r2, salt1, 1)
	run(dir, "same rules again", jsonl(), r2, salt1, 0)
	run(dir, "same rules, other salt", jsonl(), r2, salt2, 1)
	run(dir, "unmasked run", jsonl(), nil, nil, 0)
	run(dir, "masked after an unmasked dump", jsonl(), r2, salt2, 1)

	dir2 := t.TempDir()
	run(dir2, "first JSON Lines run", jsonl(), r1, salt1, 0)
	run(dir2, "switch to SQL with the same mark", mysql(), r1, salt1, 0)
	run(dir2, "switch to SQL with other rules", mysql(), r2, salt1, 1)
}

// The masked-output marker is compared from a compressed schema.json too, in
// both directions of --compress (B-299, B-300).
func TestJSONLGzipMaskedMarkerWarning(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20))", "INSERT INTO t VALUES (1,'x')")
	parse := func(comment string) *mask.Rules {
		t.Helper()
		rules, err := mask.Parse([]byte(comment+"version: 1\nrules:\n  "+db+".t.s:\n    use: fixed\n    value: hidden\n"), mask.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	r1, r2 := parse("# one\n"), parse("# two\n")
	salt1 := markDumpSalt(t, markDumpSecret)
	salt2 := markDumpSalt(t, "another-secret-salt-0123")
	const warn = "every row of the output changes"
	dir := t.TempDir()
	run := func(label string, gz bool, rules *mask.Rules, salt *mask.Salt, wantWarn int) {
		t.Helper()
		var log bytes.Buffer
		err := Run(context.Background(), Options{
			Source: e.cfg, DBs: []string{db}, OutDir: dir, Gzip: gz, Log: testLogger(&log),
			Mask: rules, MaskSalt: salt, Writer: writer.NewJSONL(datafile.Options{}),
		})
		if err != nil {
			t.Fatalf("%s: Run: %v", label, err)
		}
		if n := strings.Count(log.String(), warn); n != wantWarn {
			t.Errorf("%s: %d warnings, want %d:\n%s", label, n, wantWarn, log.String())
		}
		if strings.Contains(log.String(), markDumpSecret) || strings.Contains(log.String(), "another-secret-salt-0123") {
			t.Errorf("%s: the log holds a salt:\n%s", label, log.String())
		}
	}
	run("first plain run", false, r1, salt1, 0)
	run("plain again", false, r1, salt1, 0)
	run("switch to gzip with the same mark", true, r1, salt1, 0)
	run("gzip again", true, r1, salt1, 0)
	run("gzip with other rules", true, r2, salt1, 1)
	run("gzip with other salt", true, r2, salt2, 1)
	run("switch back to plain with the same mark", false, r2, salt2, 0)
}
