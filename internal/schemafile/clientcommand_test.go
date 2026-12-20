package schemafile

import (
	"io"
	"strings"
	"testing"
)

// The bodies below that are rejected were run by at least one real client
// (design document, section 11, B-162), or end inside a quote or comment, so
// the client's reading of what follows is unknown.
func TestHasClientCommand(t *testing.T) {
	const nbe = "NO_BACKSLASH_ESCAPES"
	cases := []struct {
		name, mode, body string
		want             bool
	}{
		{"middle of a line", "", `SET NEW.a = 1; \! touch x`, true},
		{"start of a continuation line", "", "SET NEW.a =\n\\! touch x\n1", true},
		{"other command", "", `SELECT 1 \. /tmp/x`, true},
		{"NULL shorthand", "", `SELECT \N`, true},
		{"after a string", "", `SELECT 'a' \! x`, true},
		{"after a doubled quote", "", `SELECT 'a''b' \! x`, true},
		{"backtick has no escape", "", "SELECT 1 AS `\\` \\! x", true},
		{"after a block comment", "", `SELECT 1 /* c */ \! x`, true},
		{"slash star slash does not close", "", `SELECT 1 /*/ ' */ \! x`, true},
		{"after a line comment", "", "SELECT 1 # c\n\\! x", true},
		{"dash dash without space", "", `SELECT 1 --\! x`, true},
		{"dash dash control byte", "", "SELECT 1 --\x01 \\! x", true},
		{"version comment", "", `SELECT 1 /*! \! x */`, true},
		{"future version comment", "", `SELECT 1 /*!99999 \! x */`, true},
		{"star slash star opens a comment", "", `SELECT 1 /*! 1 */* ' */ \! x`, true},
		{"hint", "", `SELECT /*+ \! x */ 1`, true},
		{"quote in a hint", "", `SELECT /*+ ' */ \! x -- '`, true},
		{"MariaDB comment, MariaDB reading", "", `SELECT 1 /*M! \! x */`, true},
		{"MariaDB comment, MySQL reading", "", `SELECT 1 /*M! ' */ \! x -- '`, true},
		{"dollar quote of 8.4", "", `SELECT $ab$ ' $ab$ \! x -- '`, true},
		{"empty dollar tag", "", `SELECT ($$ ' $$) \! x -- '`, true},
		{"no dollar quote before 8.4", "", `SELECT $$ \! x $$`, true},
		{"dollar inside a name", "", `SELECT 1 AS a$$ \! x`, true},
		{"NO_BACKSLASH_ESCAPES single", nbe, "SELECT '\\' \\! x\n -- '", true},
		{"NO_BACKSLASH_ESCAPES double", "STRICT_ALL_TABLES," + nbe, "SELECT \"\\\" \\! x\n -- \"", true},
		{"NO_BACKSLASH_ESCAPES with version comment", nbe, `SELECT '\' /*!99999 \! x */ -- '`, true},
		{"NO_BACKSLASH_ESCAPES body read with escapes", nbe, `SELECT 'C:\', 'a\b'`, true},
		{"ANSI_QUOTES on MariaDB", "ANSI_QUOTES", "SELECT 1 AS \"\\\" \\! x\n -- \"", true},
		{"unterminated quote", "", `SELECT 'a`, true},
		{"unterminated comment", "", `SELECT 1 /* a`, true},
		{"unterminated hint", "", `SELECT /*+ a`, true},
		{"a hint is forgotten at the end of its line", "", "SELECT /*+\n ' */ 1 # ' \\! x", true},
		{"version comment mark inside a comment", "", `SELECT 1 /* /*! */ ' */ \! x -- '`, true},
		{"hint mark inside a comment", "", `SELECT 1 /* /*+ */ ' */ \! x -- '`, true},
		{"comment inside a version comment", "", `SELECT 1 /*! /* */ , ' */ \! x -- ' */`, true},
		{"non-ASCII byte before a dollar quote", "", `SELECT é$$ ' $$ \! x -- '`, true},
		{"hint over lines", "", "SELECT /*+\n BKA(a)\n */ 1", false},
		{"MariaDB client restoring a MySQL ANSI_QUOTES body", "ANSI_QUOTES", `SELECT 1 /*M! , "a\"" \! x " */`, true},
		{"a byte that a latin1 client may or may not read as a name", "", `SELECT é$$ ' $$, ß$$ \! x $$ -- '`, true},
		{"dollar tag with a non-ASCII byte", "", `SELECT $é$ x`, true},
		{"hint is a comment to the 5.6 client", "", "/*+\n-- *//*M!#*/\\! x", true},
		{"dollar sign after non-ASCII in a string", "", `SELECT 'é$$'`, false},

		{"empty", "", "", false},
		{"escaped single quote", "", `SELECT '\''`, false},
		{"escaped double quote", "", `SELECT "\""`, false},
		{"backslash in backticks", "", "SELECT 1 AS `\\`", false},
		{"block comment", "", `SELECT 1 /* \! x */`, false},
		{"dash comment", "", `SELECT 1 -- \! x`, false},
		{"dash comment tab", "", "SELECT 1 --\t\\! x", false},
		{"dash comment vertical tab", "", "SELECT 1 --\v\\! x", false},
		{"dash comment form feed", "", "SELECT 1 --\f\\! x", false},
		{"dash comment carriage return", "", "SELECT 1 --\r\\! x", false},
		{"hash comment", "", `SELECT 1 # \! x`, false},
		{"hash comment keeps a carriage return", "", "SELECT 1 # c\r \\! x", false},
		{"string over lines", "", "SELECT 'a\n\\! x\n'", false},
		{"string with NO_BACKSLASH_ESCAPES", nbe, `SELECT 'a\b'`, false},
		{"hint without backslash", "", `SELECT /*+ MAX_EXECUTION_TIME(1) ' */ 1`, false},
		{"version comment with a string", "", `SELECT 1 /*!50100 , '\\' */`, false},
		{"user variable with dollars", "", `SET @a$$ = 1`, false},
	}
	for _, c := range cases {
		if got := hasClientCommand(c.body, c.mode); got != c.want {
			t.Errorf("%s: hasClientCommand(%q, %q) = %v, want %v", c.name, c.body, c.mode, got, c.want)
		}
	}
}

func TestWritersRefuseClientCommand(t *testing.T) {
	const body = "CREATE X FOR EACH ROW SET @secret = 1 \\! touch x"
	writers := map[string]func(w io.Writer, mode, create string) error{
		"trigger `n`": func(w io.Writer, mode, create string) error {
			return WriteTriggers(w, "db", []Trigger{{Name: "n", Create: create, SQLMode: mode}}, "")
		},
		"procedure `n`": func(w io.Writer, mode, create string) error {
			return WriteRoutines(w, "db", []Routine{{Name: "n", Type: "PROCEDURE", Create: create, SQLMode: mode}}, "")
		},
		"function `n`": func(w io.Writer, mode, create string) error {
			return WriteRoutines(w, "db", []Routine{{Name: "n", Type: "FUNCTION", Create: create, SQLMode: mode}}, "")
		},
		"event `n`": func(w io.Writer, mode, create string) error {
			return WriteEvents(w, "db", []Event{{Name: "n", Create: create, SQLMode: mode, TimeZone: "SYSTEM"}}, "")
		},
	}
	for who, write := range writers {
		var buf strings.Builder
		err := write(&buf, "", body)
		if err == nil || !strings.Contains(err.Error(), who) || !strings.Contains(err.Error(), "backslash") {
			t.Errorf("%s: error = %v, want one naming it and the backslash", who, err)
		} else if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "touch") {
			t.Errorf("%s: error shows the body: %v", who, err)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: wrote %q before failing", who, buf.String())
		}
		// The object's own sql_mode decides how its strings are read.
		if err := write(io.Discard, "NO_BACKSLASH_ESCAPES", "SELECT '\\' \\! x\n -- '"); err == nil {
			t.Errorf("%s: sql_mode is not passed to the check", who)
		}
	}
}

// The bodies below were run by real clients (design document, section 11,
// B-103 and B-207): the client drops the newline of a line that starts with
// delimiter outside quotes and comments, and leaves other lines alone.
func TestHasDelimiterLine(t *testing.T) {
	const nbe = "NO_BACKSLASH_ESCAPES"
	cases := []struct {
		name, mode, body string
		want             bool
	}{
		{"column 0", "", "SET @a = 1;\nDELIMITER ;\nSET @b = 2", true},
		{"lower case", "", "SET @a = 1\ndelimiter + 1;", true},
		{"mixed case", "", "SET @a = 1\nDelimiter ;", true},
		{"identifier", "", "SET @a = 1\ndelimiter_n + 1;", true},
		{"first line", "", "delimiter ;", true},
		{"after a closed string", "", "SELECT 'a'\nDELIMITER ;", true},
		{"after a closed block comment", "", "SELECT /* a\nb */ 1\nDELIMITER ;", true},
		{"after a line comment", "", "SELECT 1 # c\nDELIMITER ;", true},
		{"after a dash comment", "", "SELECT 1 -- c\nDELIMITER ;", true},
		{"after a hint on its own line", "", "SELECT /*+ a */ 1\nDELIMITER ;", true},
		{"after a version comment closed on its line", "", "SELECT /*!50100 1 */\nDELIMITER ;", true},
		{"the string is closed by a doubled quote", "", "SELECT 'a''\nb'\nDELIMITER ;", true},
		{"dollar quote of 8.4 is read as text by other clients", "", "SELECT $a$\nDELIMITER ;\n$a$", true},
		{"NO_BACKSLASH_ESCAPES string ends at the backslash", nbe, "SELECT '\\'\nDELIMITER ;\n'", true},
		{"unterminated string hides the line, body is refused elsewhere", "", "SELECT 'a\nDELIMITER ;", false},

		{"indented by spaces", "", "SET @a = 1\n  DELIMITER ;", false},
		{"indented by a tab", "", "SET @a = 1\n\tdelimiter ;", false},
		{"in a string", "", "SELECT 'a\nDELIMITER ;\nb'", false},
		{"in a double-quoted string", "", "SELECT \"a\nDELIMITER ;\nb\"", false},
		{"in a backtick name", "", "SELECT 1 AS `a\nDELIMITER ;\nb`", false},
		{"in a block comment", "", "SELECT 1 /* a\nDELIMITER ;\nb */", false},
		{"in a line comment", "", "SELECT 1 # a\n  delimiter ;", false},
		{"a quote in a line comment opens nothing", "", "SELECT 1 # '\nDELIMITER ;", true},
		{"escaped quote hides the line from a client that reads escapes", "", "SELECT '\\'\nDELIMITER ;\n'", false},
		{"in a string ending with an escaped quote", "", "SELECT 'a\\'\nDELIMITER ;\n'", false},
		{"word in the middle of a line", "", "SELECT 1 DELIMITER ;", false},
		{"shorter word", "", "SELECT 1\ndelimite", false},
		{"empty", "", "", false},
	}
	for _, c := range cases {
		if got := hasDelimiterLine(c.body, c.mode); got != c.want {
			t.Errorf("%s: hasDelimiterLine(%q, %q) = %v, want %v", c.name, c.body, c.mode, got, c.want)
		}
	}
}

func TestCheckBodyDelimiterLine(t *testing.T) {
	err := checkBody("trigger", "t", "CREATE TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW BEGIN\nDELIMITER ;\nEND", "")
	if err == nil || !strings.Contains(err.Error(), "DELIMITER") || strings.Contains(err.Error(), "BEGIN") {
		t.Errorf("checkBody error = %v, want one naming DELIMITER and not the body", err)
	}
	for _, body := range []string{
		"CREATE TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW BEGIN\n  DELIMITER ;\nEND",
		"CREATE TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW BEGIN\nSET @a = 'x\ndelimiter ;\ny';\nEND",
		"CREATE TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW BEGIN\n/* a\nDELIMITER ;\n*/\nEND",
	} {
		if err := checkBody("trigger", "t", body, ""); err != nil {
			t.Errorf("checkBody(%q) = %v, want nil", body, err)
		}
	}
}
