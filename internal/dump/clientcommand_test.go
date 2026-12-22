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
	if err := runMySQLCLI(container, e.mc.User, e.mc.Passwd, strings.NewReader("SELECT 1 "+command+"-control\n;\n"), e.commandArgs(t)...); err != nil {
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
	e.restoreMySQLCLI(t, dir, e.commandArgs(t)...)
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

// The mysql client reads the file with its own character set, which SET NAMES
// does not change. With cp932, sjis or gbk the backslash after some non-ASCII
// characters is the second byte of the character, so the quote that the
// backslash escapes closes the string and the next backslash starts a client
// command. The first line of every file (\C utf8mb4) switches the client to
// utf8mb4, so nothing runs; the same files without that line do run it. The
// value is made into a real dump (data file and trigger body), not written by
// hand.
func TestLegacyCharsetClientDoesNotRunCommandFromValue(t *testing.T) {
	e := newEnv(t)
	container := mysqlCLIContainer(t)
	db := uniqueName(t)
	marker := "/tmp/" + db
	// The value is あ' あ \! touch <marker> #: the written form doubles the
	// backslash and escapes the quote. The shell gets the rest of the line,
	// so the # keeps the closing quote out of its way.
	value := "あ'あ\\! touch " + marker + " #"
	literal := "'あ\\'あ\\\\! touch " + marker + " #'"
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE a (id INT PRIMARY KEY, v VARCHAR(200))",
		"INSERT INTO a VALUES (1, "+literal+")",
		"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.v = "+literal,
	)
	dir := t.TempDir()
	e.dump(t, dir, db)
	files := readFiles(t, dir)
	if !strings.Contains(strings.Join(mapValues(files), "\n"), literal[:len(literal)-1]) {
		t.Fatalf("the dump does not hold the value as it was written:\n%q", files)
	}
	exists := func() bool {
		return exec.Command("docker", "exec", container, "test", "-e", marker).Run() == nil
	}
	restore := func(charset string, strip bool) {
		t.Helper()
		e.exec(t, "DROP DATABASE IF EXISTS "+sqlvalue.QuoteIdent(db))
		for _, name := range sqlFiles(t, dir) {
			body := files[name]
			if strip {
				body = strings.TrimPrefix(body, "\\C utf8mb4\n")
				if body == files[name] {
					t.Fatalf("%s does not start with the client command:\n%q", name, body)
				}
			} else if !strings.HasPrefix(body, "\\C utf8mb4\nSET NAMES utf8mb4;\n") {
				t.Fatalf("%s does not start with the client command:\n%q", name, body)
			}
			// With --force a failing statement does not stop the file, as in
			// the check of B-162; errors are not the point here.
			args := []string{"exec", "-i", "-e", "MYSQL_PWD=" + e.mc.Passwd, container,
				"mysql", "-u" + e.mc.User, "--force", "--default-character-set=" + charset}
			cmd := exec.Command("docker", append(args, e.commandArgs(t)...)...)
			cmd.Stdin = strings.NewReader(body)
			_ = cmd.Run()
		}
	}
	for _, charset := range []string{"cp932", "sjis", "gbk", "big5", "gb18030", "utf8mb4", "latin1"} {
		_ = exec.Command("docker", "exec", container, "rm", "-f", marker).Run()
		restore(charset, false)
		if exists() {
			t.Errorf("--default-character-set=%s: the client ran the command from the value", charset)
		}
		var got string
		if err := e.admin.QueryRowContext(context.Background(), "SELECT v FROM "+sqlvalue.QuoteIdent(db)+".a WHERE id = 1").Scan(&got); err != nil || got != value {
			t.Errorf("--default-character-set=%s: restored value = %q, %v; want %q", charset, got, err, value)
		}
	}
	// The control: without the line, these clients run it, so the checks above
	// mean something. big5 is only logged: it did not run it with this value
	// (B-266).
	for _, charset := range []string{"cp932", "sjis", "gbk", "big5", "gb18030"} {
		_ = exec.Command("docker", "exec", container, "rm", "-f", marker).Run()
		restore(charset, true)
		ran := exists()
		t.Logf("without the first line, --default-character-set=%s runs the command: %v", charset, ran)
		if !ran && charset != "big5" {
			t.Errorf("without the first line the %s client did not run the command: the test shows nothing", charset)
		}
	}
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
