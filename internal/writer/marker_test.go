package writer

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
)

const testMark = "-- mysqldance: masked rules=0123456789abcdef salt=01234567"

// markerFiles renders every kind of file the writer w makes for the schema s:
// the schema file, the data file of each table (an empty table has one file),
// and the file of each optional interface w implements. It lists them by name, so
// a file kind that is added to a writer and not here is found by the interface
// checks below.
func markerFiles(t *testing.T, w Writer, s Schema) map[string]string {
	t.Helper()
	out := map[string]string{}
	render := func(name string, f func(io.Writer, Schema) error) {
		t.Helper()
		var b bytes.Buffer
		if err := f(&b, s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name] = b.String()
	}
	render("schema", w.WriteSchema)
	if vw, ok := w.(ViewWriter); ok {
		render("views", vw.WriteViews)
	}
	if rw, ok := w.(RoutineWriter); ok {
		render("routines", rw.WriteRoutines)
	}
	if ew, ok := w.(EventWriter); ok {
		render("events", ew.WriteEvents)
	}
	if tw, ok := w.(TriggerWriter); ok {
		render("triggers", tw.WriteTriggers)
	}
	if cw, ok := w.(ConstraintWriter); ok {
		render("constraints", cw.WriteConstraints)
	}
	var dataKeys []string
	for _, tab := range s.Tables {
		if def, ok := s.Defs[tab.Name]; ok {
			tab.Def = &def
		}
		for i, p := range dataParts(w, s.DB, tab, nil) {
			var b bytes.Buffer
			if err := p(&b); err != nil {
				t.Fatalf("data %s: %v", tab.Name, err)
			}
			key := "data " + tab.Name + " " + string(rune('0'+i))
			out[key] = b.String()
			dataKeys = append(dataKeys, key)
		}
	}
	if sf, ok := w.(SingleFile); ok {
		// A single-file writer's parts are joined into one file: the schema, then
		// the data of every table in table-name order.
		var b strings.Builder
		b.WriteString(out["schema"])
		delete(out, "schema")
		for _, k := range dataKeys {
			b.WriteString(out[k])
			delete(out, k)
		}
		out["single "+sf.SingleFileSuffix()] = b.String()
	}
	return out
}

func markerSchemas(t *testing.T) map[string]struct {
	w Writer
	s Schema
	// kinds are the files that must exist, so a writer that stops making one
	// does not pass by having nothing to check.
	kinds []string
} {
	t.Helper()
	my := Schema{
		DB: "d", CreateDatabase: "CREATE DATABASE `d`",
		Tables: []source.TableInfo{{Name: "t", Create: "CREATE TABLE `t` (\n  `id` int NOT NULL\n) ENGINE=InnoDB"}},
		Views:  []schemafile.View{{Name: "v", Create: "CREATE VIEW `v` AS select 1"}},
		Triggers: []schemafile.Trigger{{Name: "tr", Table: "t",
			Create: "CREATE TRIGGER `tr` BEFORE INSERT ON `t` FOR EACH ROW SET NEW.id = 1"}},
		Routines: []schemafile.Routine{{Name: "f", Type: "FUNCTION", Create: "CREATE FUNCTION `f`() RETURNS int RETURN 1"}},
		Events:   []schemafile.Event{{Name: "e", TimeZone: "SYSTEM", Create: "CREATE EVENT `e` ON SCHEDULE EVERY 1 DAY DO SELECT 1"}},
	}
	return map[string]struct {
		w     Writer
		s     Schema
		kinds []string
	}{
		"mysql":    {NewMySQL(datafile.Options{}), my, []string{"schema", "views", "routines", "events", "triggers", "data t 0"}},
		"sqlite":   {NewSQLite(datafile.Options{}), relationalSchema(), []string{"schema", "data parent 0", "data child 0"}},
		"d1":       {NewD1(datafile.Options{}), relationalSchema(), []string{"single .d1.sql"}},
		"postgres": {NewPostgres(datafile.Options{}), pgSchema(), []string{"schema", "constraints", "data parent 0", "data child 0"}},
	}
}

// With a mark, every file of every kind of every writer has it, once, on a line
// of its own right after the header settings; the rest of the file is what it is
// without a mark; and with none, no file has a trace of it (B-175).
func TestWritersMarkEveryFile(t *testing.T) {
	for name, c := range markerSchemas(t) {
		t.Run(name, func(t *testing.T) {
			m, ok := c.w.(Marked)
			if !ok {
				t.Fatalf("%T does not implement Marked", c.w)
			}
			m.SetMarker("")
			plain := markerFiles(t, c.w, c.s)
			m.SetMarker(testMark)
			marked := markerFiles(t, c.w, c.s)
			for _, k := range c.kinds {
				if _, ok := marked[k]; !ok {
					t.Errorf("no %q file was made (have %d files)", k, len(marked))
				}
			}
			if len(marked) != len(plain) {
				t.Fatalf("%d files with a mark, %d without", len(marked), len(plain))
			}
			for file, text := range marked {
				if n := strings.Count(text, testMark+"\n"); n != 1 {
					t.Errorf("%s: the mark is there %d times, want 1", file, n)
				}
				if strings.Contains(plain[file], "mysqldance: masked") {
					t.Errorf("%s: a file without a mark has one", file)
				}
				if got := strings.Replace(text, testMark+"\n", "", 1); got != plain[file] {
					t.Errorf("%s: apart from the mark the file changed:\n got: %q\nwant: %q", file, got, plain[file])
				}
				// The mark comes after the first statement of the settings and before
				// any object, so it is among the first lines.
				head, _, _ := strings.Cut(text, testMark)
				if strings.Count(head, "\n") > 6 {
					t.Errorf("%s: the mark is not in the header: %q", file, head)
				}
			}
		})
	}
}

// Every file starts with the settings it always had: the client command \C of
// the MySQL files stays on the first line, ahead of the mark.
func TestMySQLMarkFollowsTheClientCommand(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	w.SetMarker(testMark)
	for file, text := range markerFiles(t, w, markerSchemas(t)["mysql"].s) {
		if !strings.HasPrefix(text, "\\C utf8mb4\n") {
			t.Errorf("%s does not start with the client command: %q", file, text)
		}
	}
}
