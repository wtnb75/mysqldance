package schemafile

import (
	"strings"
	"testing"
)

func TestEscapeNULByte(t *testing.T) {
	cases := []struct {
		name, in, mode, want string
	}{
		{"in string", "SELECT 'a\x00b'", "", `SELECT 'a\0b'`},
		{"backslash then NUL", "SELECT 'a\\\x00b'", "", `SELECT 'a\0b'`},
		{"escaped backslash then NUL", "SELECT 'a\\\\\x00b'", "", `SELECT 'a\\\0b'`},
		{"double quoted string", "SELECT \"a\x00\"", "", `SELECT "a\0"`},
		{"doubled quote", "SELECT 'it''s\x00'", "", `SELECT 'it''s\0'`},
		{"escaped quote", "SELECT 'it\\'s\x00'", "", `SELECT 'it\'s\0'`},
		{"two NULs", "SELECT '\x00\x00'", "", `SELECT '\0\0'`},
		{"in executable comment", "/*! SELECT 'a\x00' */", "", `/*! SELECT 'a\0' */`},
		{"no NUL", "SELECT 'a\\\\b' -- c", "", "SELECT 'a\\\\b' -- c"},
		{"no NUL under NO_BACKSLASH_ESCAPES", "SELECT 'C:\\'", "NO_BACKSLASH_ESCAPES", "SELECT 'C:\\'"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := escapeNULByte("trigger", "t1", c.in, c.mode)
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestEscapeNULByteRefuses(t *testing.T) {
	cases := []struct {
		name, in, mode string
	}{
		{"NO_BACKSLASH_ESCAPES", "SELECT 'a\x00b'", "STRICT_ALL_TABLES,NO_BACKSLASH_ESCAPES"},
		{"hash comment", "SELECT 1 # a\x00b\n", ""},
		{"dash comment", "SELECT 1 -- a\x00b\n", ""},
		{"block comment", "SELECT 1 /* a\x00b */", ""},
		{"hint comment", "SELECT /*+ a\x00b */ 1", ""},
		{"outside strings", "SELECT\x001", ""},
		{"quoted name", "SELECT `a\x00b`", ""},
		{"ANSI_QUOTES name", "SELECT \"a\x00b\"", "ANSI_QUOTES"},
		{"string that does not end", "SELECT 'a\x00b", ""},
		{"versioned executable comment", "/*!50000 SELECT 'a\x00' */", ""},
		{"MariaDB executable comment", "/*M! SELECT 'a\x00' */", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := escapeNULByte("trigger", "t1", c.in, c.mode)
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), "`t1`") || !strings.Contains(err.Error(), "trigger") {
				t.Errorf("error does not name the object: %v", err)
			}
			if strings.Contains(err.Error(), "SELECT") {
				t.Errorf("error holds the body: %v", err)
			}
		})
	}
}

func TestDropSetCreateEscapesNULByte(t *testing.T) {
	ss, err := dropSetCreate("TRIGGER", "t1", "", "CREATE TRIGGER t1 BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 'x\x00y'")
	if err != nil {
		t.Fatal(err)
	}
	if got := ss[2]; strings.ContainsRune(got, 0) || !strings.HasSuffix(got, `'x\0y'`) {
		t.Errorf("create = %q", got)
	}
}

func TestWriteEventsEscapesNULByte(t *testing.T) {
	var b strings.Builder
	ev := Event{Name: "e1", SQLMode: "", TimeZone: "SYSTEM", Create: "CREATE EVENT e1 ON SCHEDULE EVERY 1 DAY DO SET @a = 'x\x00y'"}
	if err := WriteEvents(&b, "db", []Event{ev}, ""); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); strings.ContainsRune(got, 0) || !strings.Contains(got, `'x\0y'`) {
		t.Errorf("events file = %q", got)
	}
}
