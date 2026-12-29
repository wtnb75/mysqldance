package dump

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/writer"
)

const (
	markA = "-- mysqldance: masked rules=aaaaaaaaaaaaaaaa salt=11111111"
	markB = "-- mysqldance: masked rules=bbbbbbbbbbbbbbbb salt=11111111"
)

// markerRun puts an earlier schema file for each of dbs in a directory (a nil
// text leaves the database without one) and runs the check with now as the line
// of this run. It returns what was logged.
func markerRun(t *testing.T, earlier map[string][]byte, gz bool, now string) string {
	t.Helper()
	dir := t.TempDir()
	var dbs []string
	plans := map[string]*naming.Plan{}
	for _, db := range []string{"a", "b"} {
		dbs = append(dbs, db)
		plan := naming.NewPlanWith(db, nil, naming.PlanOptions{Gzip: gz})
		plans[db] = plan
		text, ok := earlier[db]
		if !ok {
			continue
		}
		if gz {
			var b bytes.Buffer
			zw := gzip.NewWriter(&b)
			_, _ = zw.Write(text)
			_ = zw.Close()
			text = b.Bytes()
		}
		if err := os.WriteFile(filepath.Join(dir, plan.SchemaFile()), text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	warnMarkerChange(testLogger(&log), Options{OutDir: dir, DBs: dbs}, now, plans)
	return log.String()
}

func schemaWith(mark string) []byte {
	return []byte(datafile.HeaderSettings() + mark + "\n" + "\nCREATE DATABASE IF NOT EXISTS `a`;\nUSE `a`;\n")
}

func TestWarnMarkerChange(t *testing.T) {
	plainSchema := []byte(datafile.Header("a") + "\nDROP TABLE IF EXISTS `t`;\nCREATE TABLE `t` (x int);\n")
	cases := []struct {
		name    string
		earlier map[string][]byte
		gz      bool
		now     string
		warns   int
	}{
		{"same mark", map[string][]byte{"a": schemaWith(markA), "b": schemaWith(markA)}, false, markA, 0},
		{"same mark, gzip", map[string][]byte{"a": schemaWith(markA)}, true, markA, 0},
		{"other rules", map[string][]byte{"a": schemaWith(markB)}, false, markA, 1},
		{"other rules, gzip", map[string][]byte{"a": schemaWith(markB)}, true, markA, 1},
		{"earlier dump was not masked", map[string][]byte{"a": plainSchema}, false, markA, 1},
		{"no earlier dump", nil, false, markA, 0},
		{"earlier file empty", map[string][]byte{"a": {}}, false, markA, 1},
		{"a run without masking has no mark to compare", map[string][]byte{"a": schemaWith(markB)}, false, "", 0},
		{"two databases differ, one warning", map[string][]byte{"a": schemaWith(markB), "b": plainSchema}, false, markA, 1},
		{"only the second differs", map[string][]byte{"a": schemaWith(markA), "b": schemaWith(markB)}, false, markA, 1},
		{"a database without an earlier file is skipped", map[string][]byte{"b": schemaWith(markA)}, false, markA, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			log := markerRun(t, c.earlier, c.gz, c.now)
			if n := strings.Count(log, "level=WARN"); n != c.warns {
				t.Errorf("%d warnings, want %d:\n%s", n, c.warns, log)
			}
			if c.warns > 0 && !strings.Contains(log, "every row") {
				t.Errorf("the warning does not say that every row changes:\n%s", log)
			}
		})
	}
}

// schemaJsonWith builds a JSON Lines schema file with or without the masked
// object of the mark (B-299); "" is an unmasked schema.
func schemaJsonWith(mark string) []byte {
	if mark == "" {
		return []byte("{\"database\":\"a\",\"format\":\"mysqldance-jsonl-1\"}\n")
	}
	rules, salt, ok := mask.MarkerParts(mark)
	if !ok {
		panic("bad mark in test: " + mark)
	}
	return fmt.Appendf(nil, "{\"database\":\"a\",\"format\":\"mysqldance-jsonl-1\",\"masked\":{\"rules\":%q,\"salt\":%q}}\n", rules, salt)
}

// earlierSchema is the earlier schema file of a database for markerRunFormat:
// the schema file of the SQL or JSON Lines format, or the single file of
// --target d1 (d1).
type earlierSchema struct {
	jsonl bool
	d1    bool
	gz    bool
	text  []byte
}

// markerRunFormat is markerRun for either current format and an earlier schema
// file of either format or --target d1 (B-299). now is the mark of the run.
func markerRunFormat(t *testing.T, earlier map[string]earlierSchema, currentJSONL, gz bool, now string) string {
	t.Helper()
	var w writer.Writer = writer.NewMySQL(datafile.Options{})
	if currentJSONL {
		w = writer.NewJSONL(datafile.Options{})
	}
	return markerRunWith(t, earlier, currentJSONL, w, gz, now)
}

// markerRunWith is markerRunFormat with the writer currentJSONL stands for:
// markerRunFormat for SQL or JSON Lines, or the D1 writer.
func markerRunWith(t *testing.T, earlier map[string]earlierSchema, currentJSONL bool, w writer.Writer, gz bool, now string) string {
	t.Helper()
	dir := t.TempDir()
	var dbs []string
	plans := map[string]*naming.Plan{}
	for _, db := range []string{"a", "b"} {
		dbs = append(dbs, db)
		plan := naming.NewPlanWith(db, nil, naming.PlanOptions{Gzip: gz, JSONL: currentJSONL})
		plans[db] = plan
		e, ok := earlier[db]
		if !ok {
			continue
		}
		text := e.text
		if e.gz {
			var b bytes.Buffer
			zw := gzip.NewWriter(&b)
			_, _ = zw.Write(text)
			_ = zw.Close()
			text = b.Bytes()
		}
		earlierPlan := naming.NewPlanWith(db, nil, naming.PlanOptions{Gzip: e.gz, JSONL: e.jsonl})
		name := earlierPlan.SchemaFile()
		if e.d1 {
			name = earlierPlan.D1File()
		}
		if err := os.WriteFile(filepath.Join(dir, name), text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	warnMarkerChange(testLogger(&log), Options{OutDir: dir, DBs: dbs, Writer: w}, now, plans)
	return log.String()
}

// The masked-output comparison reads an earlier schema.json and, after a format
// switch, an earlier schema.sql (B-299).
func TestWarnMarkerChangeAcrossFormats(t *testing.T) {
	for _, c := range []struct {
		name      string
		earlier   earlierSchema
		current   bool
		gz        bool
		now       string
		wantsWarn bool
	}{
		{"jsonl same mark", earlierSchema{jsonl: true, text: schemaJsonWith(markA)}, true, false, markA, false},
		{"jsonl other mark", earlierSchema{jsonl: true, text: schemaJsonWith(markB)}, true, false, markA, true},
		{"jsonl earlier unmasked", earlierSchema{jsonl: true, text: schemaJsonWith("")}, true, false, markA, true},
		{"jsonl earlier empty file", earlierSchema{jsonl: true, text: nil}, true, false, markA, false},
		{"jsonl earlier invalid json", earlierSchema{jsonl: true, text: []byte("not json")}, true, false, markA, false},
		{"jsonl earlier malformed masked", earlierSchema{jsonl: true, text: []byte(`{"database":"a","masked":{"rules":"x"}}`)}, true, false, markA, false},
		{"jsonl now unmasked", earlierSchema{jsonl: true, text: schemaJsonWith(markB)}, true, false, "", false},
		{"jsonl after sql same mark", earlierSchema{text: schemaWith(markA)}, true, false, markA, false},
		{"jsonl after sql other mark", earlierSchema{text: schemaWith(markB)}, true, false, markA, true},
		{"jsonl after sql unmasked", earlierSchema{text: []byte(datafile.Header("a"))}, true, false, markA, true},
		{"jsonl after sql gzip same mark", earlierSchema{gz: true, text: schemaWith(markA)}, true, false, markA, false},
		{"jsonl after sql gzip other mark", earlierSchema{gz: true, text: schemaWith(markB)}, true, false, markA, true},
		{"sql after jsonl same mark", earlierSchema{jsonl: true, text: schemaJsonWith(markA)}, false, false, markA, false},
		{"sql after jsonl other mark", earlierSchema{jsonl: true, text: schemaJsonWith(markB)}, false, false, markA, true},
		{"sql after jsonl unmasked", earlierSchema{jsonl: true, text: schemaJsonWith("")}, false, false, markA, true},
		{"sql gzip after jsonl same mark", earlierSchema{jsonl: true, text: schemaJsonWith(markA)}, false, true, markA, false},
		{"sql gzip after jsonl other mark", earlierSchema{jsonl: true, text: schemaJsonWith(markB)}, false, true, markA, true},
		{"jsonl after d1 same mark", earlierSchema{d1: true, text: schemaWith(markA)}, true, false, markA, false},
		{"jsonl after d1 other mark", earlierSchema{d1: true, text: schemaWith(markB)}, true, false, markA, true},
		{"jsonl after d1 unmasked", earlierSchema{d1: true, text: []byte(datafile.Header("a"))}, true, false, markA, true},
		{"jsonl after d1 gzip same mark", earlierSchema{d1: true, gz: true, text: schemaWith(markA)}, true, false, markA, false},
		{"jsonl after d1 gzip other mark", earlierSchema{d1: true, gz: true, text: schemaWith(markB)}, true, false, markA, true},
		{"sql after d1 other mark", earlierSchema{d1: true, text: schemaWith(markB)}, false, false, markA, true},
		{"sql after d1 gzip same mark", earlierSchema{d1: true, gz: true, text: schemaWith(markA)}, false, true, markA, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			log := markerRunFormat(t, map[string]earlierSchema{"a": c.earlier}, c.current, c.gz, c.now)
			want := 0
			if c.wantsWarn {
				want = 1
			}
			if n := strings.Count(log, "level=WARN"); n != want {
				t.Errorf("%d warnings, want %d:\n%s", n, want, log)
			}
			if c.wantsWarn && !strings.Contains(log, "every row") {
				t.Errorf("the warning does not say that every row changes:\n%s", log)
			}
		})
	}
}

// A run with --target d1 compares against an earlier D1 file, an earlier SQL
// schema file or an earlier JSON Lines schema file (B-299).
func TestWarnMarkerChangeAfterD1(t *testing.T) {
	for _, c := range []struct {
		name      string
		earlier   earlierSchema
		gz        bool
		now       string
		wantsWarn bool
	}{
		{"d1 same mark", earlierSchema{d1: true, text: schemaWith(markA)}, false, markA, false},
		{"d1 other mark", earlierSchema{d1: true, text: schemaWith(markB)}, false, markA, true},
		{"d1 gzip same mark", earlierSchema{d1: true, gz: true, text: schemaWith(markA)}, true, markA, false},
		{"d1 gzip other mark", earlierSchema{d1: true, gz: true, text: schemaWith(markB)}, true, markA, true},
		{"sql earlier other mark", earlierSchema{text: schemaWith(markB)}, false, markA, true},
		{"sql earlier unmasked", earlierSchema{text: []byte(datafile.Header("a"))}, false, markA, true},
		{"jsonl earlier other mark", earlierSchema{jsonl: true, text: schemaJsonWith(markB)}, false, markA, true},
		{"jsonl earlier unmasked", earlierSchema{jsonl: true, text: schemaJsonWith("")}, false, markA, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			log := markerRunWith(t, map[string]earlierSchema{"a": c.earlier}, false, writer.NewD1(datafile.Options{}), c.gz, c.now)
			want := 0
			if c.wantsWarn {
				want = 1
			}
			if n := strings.Count(log, "level=WARN"); n != want {
				t.Errorf("%d warnings, want %d:\n%s", n, want, log)
			}
			if c.wantsWarn && !strings.Contains(log, "every row") {
				t.Errorf("the warning does not say that every row changes:\n%s", log)
			}
		})
	}
}

// An unreadable earlier file (a directory in its place, or a broken gzip) is no
// reason to warn.
func TestWarnMarkerChangeUnreadable(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlanWith("a", nil, naming.PlanOptions{Gzip: true})
	if err := os.WriteFile(filepath.Join(dir, plan.SchemaFile()), []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	warnMarkerChange(testLogger(&log), Options{OutDir: dir, DBs: []string{"a"}}, markA, map[string]*naming.Plan{"a": plan})
	if log.Len() != 0 {
		t.Errorf("logged for an unreadable file:\n%s", log.String())
	}
	if _, ok := previousMarker(filepath.Join(dir, "no-such-file")); ok {
		t.Error("a missing file was read")
	}
}

// An archive is replaced whole: nothing is compared.
func TestWarnMarkerChangeArchive(t *testing.T) {
	dir := t.TempDir()
	plan := naming.NewPlanWith("a", nil, naming.PlanOptions{})
	var log bytes.Buffer
	warnMarkerChange(testLogger(&log), Options{OutDir: dir, DBs: []string{"a"}, Archive: true}, markA, map[string]*naming.Plan{"a": plan})
	if log.Len() != 0 {
		t.Errorf("logged for an archive:\n%s", log.String())
	}
}

// markDumpRules is maskTestRules with the comment line c added, so the hash of
// the file differs and the rules do the same.
func markDumpRules(t *testing.T, db, c string) *mask.Rules {
	t.Helper()
	src := fmt.Sprintf("# %s\nversion: 1\nrules:\n  %[2]s.users.email:\n    use: fixed\n    value: masked@example.invalid\n"+
		"  %[2]s.users.age:\n    use: nullify\n  %[2]s.logs.msg:\n    use: fixed\n    value: hidden\n", c, db)
	rules, err := mask.Parse([]byte(src), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func markDumpSalt(t *testing.T, s string) *mask.Salt {
	t.Helper()
	salt, err := mask.LoadSalt("", func(string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	return &salt
}

const markDumpSecret = "0123456789-the-secret-salt"

// A masked dump says so at the top of every file (B-175): for every target the
// line is the same in every file, the bytes are those of every other run (twice,
// one reader and two), another salt or other rules give another line, the salt
// is in no file and no log, a dump without rules has no line, and the files
// restore (MySQL, SQLite; PostgreSQL when a server is given).
func TestMaskDumpMarker(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE users (id INT PRIMARY KEY, email VARCHAR(40) NOT NULL, age INT NULL, note VARCHAR(30) NULL)",
		"INSERT INTO users VALUES (1,'alice-RAW@x.test',31,'n1'),(2,'bob-RAW@x.test',NULL,NULL)",
		"CREATE TABLE logs (msg VARCHAR(40), n INT)",
		"INSERT INTO logs VALUES ('zRAW',1),('aRAW',2)",
		"CREATE VIEW v_users AS SELECT id, note FROM users",
		"CREATE TRIGGER users_bi BEFORE INSERT ON users FOR EACH ROW SET NEW.note = NEW.note",
	)
	run := func(jobs int, tgt writer.Writer, rules *mask.Rules, salt *mask.Salt) (string, map[string]string, string) {
		t.Helper()
		dir := t.TempDir()
		cfg := e.cfg
		cfg.Jobs = jobs
		var log bytes.Buffer
		opt := Options{Source: cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: rules, MaskSalt: salt, Writer: tgt}
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return dir, readFiles(t, dir), log.String()
	}
	rules := markDumpRules(t, db, "one")
	salt := markDumpSalt(t, markDumpSecret)
	want := mask.Marker(rules, salt)
	for name, mk := range map[string]func() writer.Writer{
		"mysql":    func() writer.Writer { return writer.NewMySQL(datafile.Options{}) },
		"sqlite":   func() writer.Writer { return writer.NewSQLite(datafile.Options{}) },
		"postgres": func() writer.Writer { return writer.NewPostgres(datafile.Options{}) },
	} {
		t.Run(name, func(t *testing.T) {
			_, first, log := run(1, mk(), rules, salt)
			if len(first) < 2 {
				t.Fatalf("only %d file(s) were written", len(first))
			}
			for file, text := range first {
				if strings.Count(text, want+"\n") != 1 {
					t.Errorf("%s does not hold the line once", file)
				}
				if strings.Contains(text, markDumpSecret) {
					t.Errorf("%s holds the salt", file)
				}
			}
			if strings.Contains(log, markDumpSecret) {
				t.Errorf("the log holds the salt:\n%s", log)
			}
			for _, c := range []struct {
				name string
				jobs int
			}{{"again", 1}, {"jobs 2", 2}} {
				_, got, _ := run(c.jobs, mk(), rules, salt)
				if !reflect.DeepEqual(got, first) {
					t.Errorf("%s: the files differ from the first run", c.name)
				}
			}
			_, other, _ := run(1, mk(), rules, markDumpSalt(t, "another-secret-salt-0123"))
			_, otherRules, _ := run(1, mk(), markDumpRules(t, db, "two"), salt)
			for file, text := range first {
				if other[file] == text || otherRules[file] == text {
					t.Errorf("%s is the same under another salt or other rules", file)
				}
			}
			// Without rules the files hold no trace of it.
			_, plain, _ := run(1, mk(), nil, nil)
			for file, text := range plain {
				if strings.Contains(text, "mysqldance: masked") {
					t.Errorf("%s of an unmasked dump has the line", file)
				}
			}
		})
	}

	t.Run("restore", func(t *testing.T) {
		dir, _, _ := run(1, writer.NewMySQL(datafile.Options{}), rules, salt)
		e.restore(t, dir)
		sdir, _, _ := run(1, writer.NewSQLite(datafile.Options{}), rules, salt)
		restoreSQLite(t, sdir)
		if os.Getenv("MYSQLDANCE_TEST_PG_DSN") != "" {
			pdir, _, _ := run(1, writer.NewPostgres(datafile.Options{}), rules, salt)
			newPGEnv(t).restore(t, pdir)
		}
	})

	// The second run into the same directory warns once when the line differs,
	// and not when it is the same or there was no earlier dump.
	t.Run("warning", func(t *testing.T) {
		dir := t.TempDir()
		dump := func(r *mask.Rules, s *mask.Salt) string {
			t.Helper()
			var log bytes.Buffer
			opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log), Mask: r, MaskSalt: s}
			if err := Run(context.Background(), opt); err != nil {
				t.Fatalf("Run: %v", err)
			}
			return log.String()
		}
		const warn = "every row of the output changes"
		if log := dump(rules, salt); strings.Contains(log, warn) {
			t.Errorf("warned with no earlier dump:\n%s", log)
		}
		if log := dump(rules, salt); strings.Contains(log, warn) {
			t.Errorf("warned for the same rules and salt:\n%s", log)
		}
		log := dump(rules, markDumpSalt(t, "another-secret-salt-0123"))
		if n := strings.Count(log, warn); n != 1 {
			t.Errorf("%d warnings for another salt, want 1:\n%s", n, log)
		}
		if strings.Contains(log, markDumpSecret) || strings.Contains(log, "another-secret-salt-0123") {
			t.Errorf("the warning holds a salt:\n%s", log)
		}
		if log := dump(markDumpRules(t, db, "two"), markDumpSalt(t, "another-secret-salt-0123")); strings.Count(log, warn) != 1 {
			t.Errorf("no warning for other rules:\n%s", log)
		}
		// An earlier dump that was not masked.
		dir = t.TempDir()
		if log := dump(nil, nil); strings.Contains(log, warn) {
			t.Errorf("warned for a run without rules:\n%s", log)
		}
		if log := dump(rules, salt); strings.Count(log, warn) != 1 {
			t.Errorf("no warning after an unmasked dump:\n%s", log)
		}
	})
}
