package dump

import (
	"bytes"
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

// A body the mysql client would run a shell command from fails the run, naming
// the object and not the body, and the earlier dump stays. To the server a hint
// comment is a comment, which it keeps, but MySQL's client runs a command in
// it, so such a body can really be stored.
func TestClientCommandInBodyKeepsEarlierDump(t *testing.T) {
	e := newEnv(t)
	const command = "/*+ \\! touch /tmp/mysqldance_secret */"
	for _, c := range []struct{ who, create, drop string }{
		{"trigger `bad`", "CREATE TRIGGER bad BEFORE INSERT ON a FOR EACH ROW SET NEW.v = 1 " + command, "DROP TRIGGER bad"},
		{"procedure `bad`", "CREATE PROCEDURE bad() BEGIN\n  SET @x = 1; " + command + "\n  SET @y = 2;\nEND", "DROP PROCEDURE bad"},
		{"event `bad`", "CREATE EVENT bad ON SCHEDULE AT '2037-06-01' DISABLE DO BEGIN\n  SET @x =\n" + command + " 1;\nEND", "DROP EVENT bad"},
	} {
		db := uniqueName(t)
		e.createDB(t, db)
		e.exec(t, "CREATE TABLE a (id INT PRIMARY KEY, v INT)", "INSERT INTO a VALUES (1, 1)")
		dir := t.TempDir()
		e.dump(t, dir, db)
		before := readFiles(t, dir)
		e.exec(t, "INSERT INTO a VALUES (2, 2)", c.create)

		var log bytes.Buffer
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Log: testLogger(&log)})
		if err == nil || !strings.Contains(err.Error(), c.who) || !strings.Contains(err.Error(), "backslash") {
			t.Errorf("%s: Run = %v, want an error naming it and the backslash", c.who, err)
		} else if strings.Contains(err.Error()+log.String(), "mysqldance_secret") {
			t.Errorf("%s: the body is shown:\n%v\n%s", c.who, err, log.String())
		}
		if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
			t.Errorf("%s: the earlier dump changed\nbefore: %q\nafter:  %q", c.who, before, after)
		}
		e.exec(t, c.drop)
	}
}

// Backslashes in strings and comments are written as they are, and the real
// client reads them as text: nothing runs while the dump is restored. The
// restored comments are not compared: the client may strip them.
func TestQuotedClientCommandDoesNotRun(t *testing.T) {
	e := newEnv(t)
	container := mysqlCLIContainer(t)
	db := uniqueName(t)
	marker := "/tmp/" + db
	command := `\! touch ` + marker
	// In a string the backslash is written twice, so the value keeps one.
	literal := `\` + command
	exists := func(path string) bool {
		return exec.Command("docker", "exec", container, "test", "-e", path).Run() == nil
	}
	// The control: outside quotes this client does run the command, so a marker
	// that is missing below means something.
	if err := runMySQLCLI(container, e.mc.User, e.mc.Passwd, strings.NewReader("SELECT 1 "+command+"-control\n;\n")); err != nil {
		t.Fatal(err)
	}
	if !exists(marker + "-control") {
		t.Fatal("the client did not run a command outside quotes")
	}
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE a (id INT PRIMARY KEY, v VARCHAR(200))",
		"CREATE PROCEDURE p() BEGIN\n"+
			"  /* "+command+" */\n"+
			"  # "+command+"\n"+
			"  -- "+command+"\n"+
			"  SELECT '"+literal+"', \"\\\""+literal+"\", '\\'';\n"+
			"END",
		"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.v = 'x\n"+literal+"\n'",
	)
	triggers := e.triggerDefs(t, db)
	dir := t.TempDir()
	e.dump(t, dir, db)

	e.exec(t, "DROP DATABASE "+sqlvalue.QuoteIdent(db))
	e.restoreMySQLCLI(t, dir)
	if exists(marker) {
		t.Errorf("the client ran a command: %s exists", marker)
	}
	var got string
	if err := e.admin.QueryRowContext(context.Background(), "SELECT ROUTINE_DEFINITION FROM information_schema.ROUTINES"+
		" WHERE ROUTINE_SCHEMA = ?", db).Scan(&got); err != nil || !strings.Contains(got, command) {
		t.Errorf("restored procedure = %q, %v; want its strings to hold %q", got, err, command)
	}
	if got := e.triggerDefs(t, db); !reflect.DeepEqual(got, triggers) {
		t.Errorf("triggers differ after restore\nbefore: %q\nafter:  %q", triggers, got)
	}
}
