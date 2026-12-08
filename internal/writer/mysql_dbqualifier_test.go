package writer

import (
	"bytes"
	"slices"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/schemafile"
)

// A body that names the dumped database restores pointing at the original one
// under another database name (B-154): the MySQL writer warns once per object,
// in the order kind, then name, and leaves the output as it is.
func TestMySQLWarnsAboutDatabaseNameInBodies(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	s := Schema{
		DB: "app", CreateDatabase: "CREATE DATABASE `app`",
		Triggers: []schemafile.Trigger{
			{Name: "t_b", Table: "t", Create: "CREATE TRIGGER `t_b` BEFORE INSERT ON `t` FOR EACH ROW INSERT INTO `app`.`log` VALUES (1)"},
			{Name: "t_clean", Table: "t", Create: "CREATE TRIGGER `t_clean` BEFORE INSERT ON `t` FOR EACH ROW SET NEW.a = 'app.x'"},
			{Name: "t_a", Table: "t", Create: "CREATE TRIGGER `t_a` AFTER INSERT ON `t` FOR EACH ROW INSERT INTO app.log VALUES (2) -- app.y\n"},
			// MariaDB returns the heading qualified; it is stripped, so it is no mention.
			{Name: "t_heading", Table: "t", Create: "CREATE TRIGGER `app`.`t_heading` BEFORE INSERT ON `app`.`t` FOR EACH ROW SET NEW.a = 1"},
			{Name: "t_other", Table: "t", Create: "CREATE TRIGGER `t_other` AFTER INSERT ON `t` FOR EACH ROW INSERT INTO other.log VALUES (2)"},
		},
		Routines: []schemafile.Routine{
			{Name: "r_fn", Type: "FUNCTION", Create: "CREATE FUNCTION `r_fn`() RETURNS int RETURN app.f()"},
			{Name: "r_proc", Type: "PROCEDURE", Create: "CREATE PROCEDURE `r_proc`() SELECT * FROM `app`.t"},
			{Name: "r_a", Type: "FUNCTION", Create: "CREATE FUNCTION `r_a`() RETURNS int RETURN `app`.f()"},
		},
		Events: []schemafile.Event{
			{Name: "e", Create: "CREATE EVENT `e` ON SCHEDULE EVERY 1 DAY DO DELETE FROM app.log", TimeZone: "SYSTEM"},
			{Name: "e_clean", Create: "CREATE EVENT `e_clean` ON SCHEDULE EVERY 1 DAY DO DELETE FROM log", TimeZone: "SYSTEM"},
		},
	}
	var warns []string
	s.Warn = func(w Warning) {
		if w.Info || w.Table != "" {
			t.Errorf("warning %+v: want a WARN without a table", w)
		}
		warns = append(warns, w.Message)
	}

	var out [3]bytes.Buffer
	if err := w.WriteTriggers(&out[0], s); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteRoutines(&out[1], s); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteEvents(&out[2], s); err != nil {
		t.Fatal(err)
	}
	const tail = " may refer to database `app` by name in its body: restored under another database name, it keeps pointing at the original database"
	want := []string{
		"trigger `t_a`" + tail,
		"trigger `t_b`" + tail,
		"function `r_a`" + tail,
		"function `r_fn`" + tail,
		"procedure `r_proc`" + tail,
		"event `e`" + tail,
	}
	if !slices.Equal(warns, want) {
		t.Errorf("warnings = %q\n want %q", warns, want)
	}

	// The warnings do not change the files, and a nil Warn is allowed.
	s.Warn = nil
	var quiet [3]bytes.Buffer
	if err := w.WriteTriggers(&quiet[0], s); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteRoutines(&quiet[1], s); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteEvents(&quiet[2], s); err != nil {
		t.Fatal(err)
	}
	for i := range out {
		if out[i].String() != quiet[i].String() {
			t.Errorf("file %d: Warn changed the output", i)
		}
	}
	if !bytes.Contains(out[0].Bytes(), []byte("INSERT INTO `app`.`log`")) {
		t.Errorf("the trigger body was changed:\n%s", out[0].String())
	}
}

// The scan reads each object under the sql_mode it was created with. The quote
// in the comment closes the string for a reading with escapes, as a body the
// writer accepts must be closed under that reading too.
func TestMySQLWarnsAboutDatabaseNameInBodiesUsesSQLMode(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	create := `CREATE EVENT ` + "`e`" + ` ON SCHEDULE EVERY 1 DAY DO BEGIN SET @x = 'a\'; DELETE FROM app.log; # '` + "\nEND"
	for mode, want := range map[string]int{"": 0, "NO_BACKSLASH_ESCAPES": 1} {
		var warns []string
		s := Schema{DB: "app", Events: []schemafile.Event{{Name: "e", Create: create, SQLMode: mode, TimeZone: "SYSTEM"}},
			Warn: func(w Warning) { warns = append(warns, w.Message) }}
		if err := w.WriteEvents(&bytes.Buffer{}, s); err != nil {
			t.Fatal(err)
		}
		if len(warns) != want {
			t.Errorf("sql_mode %q: warnings = %q, want %d", mode, warns, want)
		}
	}
}

// Where the server folds the case of database names, a body that spells the
// name in another case names the same database.
func TestMySQLWarnsAboutDatabaseNameInBodiesFoldsCase(t *testing.T) {
	w := NewMySQL(datafile.Options{})
	s := Schema{
		DB: "app", FoldCase: true,
		Events: []schemafile.Event{{Name: "e", Create: "CREATE EVENT `e` ON SCHEDULE EVERY 1 DAY DO DELETE FROM APP.log", TimeZone: "SYSTEM"}},
	}
	var warns []string
	s.Warn = func(w Warning) { warns = append(warns, w.Message) }
	if err := w.WriteEvents(&bytes.Buffer{}, s); err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 {
		t.Errorf("warnings = %q, want one", warns)
	}
	s.FoldCase = false
	warns = nil
	if err := w.WriteEvents(&bytes.Buffer{}, s); err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %q, want none for a case-sensitive server", warns)
	}
}
