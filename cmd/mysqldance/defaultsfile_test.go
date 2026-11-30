package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeDefaults writes an option file with mode 0600 and returns its path.
func writeDefaults(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "my.cnf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseDefaultsFile(t *testing.T) {
	for _, tt := range []struct {
		name    string
		content string
		want    defaultsValues
	}{
		{
			"client group",
			"[client]\nhost = db.example\nport=3307\nuser = me\npassword = secret\nsocket = /run/my.sock\n",
			defaultsValues{host: "db.example", port: 3307, user: "me", password: "secret", socket: "/run/my.sock",
				hasHost: true, hasPort: true, hasUser: true, hasPassword: true, hasSocket: true},
		},
		{
			"mysqldance group wins over the earlier client group",
			"[mysqldance]\nuser = tool\n[client]\nuser = other\nhost = a\n[mysqldance]\nhost = b\n",
			defaultsValues{host: "b", user: "tool", hasHost: true, hasUser: true},
		},
		{
			"later line of a group wins",
			"[client]\nuser = a\nuser = b\n",
			defaultsValues{user: "b", hasUser: true},
		},
		{
			"comments, blank lines, other groups and other keys are ignored",
			"# top\n; also\n\n[mysqld]\nuser = server\nport = 1\n[client]\ndefault-character-set = utf8mb4\nskip-ssl\n  # indented\nuser = me # trailing\n",
			defaultsValues{user: "me", hasUser: true},
		},
		{
			"quoted values keep spaces and comment marks",
			"[client]\npassword = \"a b # c\"\nuser = 'x y'\n",
			defaultsValues{password: "a b # c", user: "x y", hasPassword: true, hasUser: true},
		},
		{
			"escapes in a quoted value",
			"[client]\npassword = \"a\\\\b\\\"c\"\n",
			defaultsValues{password: `a\b"c`, hasPassword: true},
		},
		{
			"escapes work outside quotes too, and an unknown one is kept",
			"[client]\npassword = a\\\\b\\sc\\d\n",
			defaultsValues{password: `a\b c\d`, hasPassword: true},
		},
		{
			"include lines are ignored",
			"!include /nonexistent.cnf\n!includedir /nonexistent\n[client]\nuser = me\n",
			defaultsValues{user: "me", hasUser: true},
		},
		{
			"spaces around the group name and a crlf",
			"[ client ]\r\nuser = me\r\n",
			defaultsValues{user: "me", hasUser: true},
		},
		{
			"a UTF-8 byte order mark is skipped",
			"\ufeff[client]\nuser = me\n",
			defaultsValues{user: "me", hasUser: true},
		},
		{
			"keys are case-sensitive, as in MySQL",
			"[client]\nuser = low\nUSER = me\n",
			defaultsValues{user: "low", hasUser: true},
		},
		{
			"an empty password is a value",
			"[client]\npassword =\n",
			defaultsValues{hasPassword: true},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseDefaults(strings.NewReader(tt.content))
			if err != nil {
				t.Fatalf("parseDefaults: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseDefaultsFileErrors(t *testing.T) {
	for name, content := range map[string]string{
		"key before a group":         "user = me\n",
		"unterminated group":         "[client\nuser = me\n",
		"bad port":                   "[client]\nport = abc\n",
		"port out of range":          "[client]\nport = 70000\n",
		"unterminated quote":         "[client]\npassword = \"abc\n",
		"text after the quote":       "[client]\npassword = \"abc\" def\n",
		"our key with no value":      "[client]\nuser\n",
		"unterminated group at name": "[\n",
		"bare line with a space":     "[client]\npassword secret\n",
		"empty host":                 "[client]\nhost =\n",
		"port with a sign":           "[client]\nport = +3306\n",
		"include lookalike":          "!includefoo\n[client]\nuser = me\n",
	} {
		if _, err := parseDefaults(strings.NewReader(content)); err == nil {
			t.Errorf("%s: parseDefaults must fail", name)
		}
	}
}

func TestParseDefaultsErrorDoesNotShowThePassword(t *testing.T) {
	_, err := parseDefaults(strings.NewReader("[client]\npassword = \"topsecret\" junk\n"))
	if err == nil {
		t.Fatal("must fail")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Errorf("the password is in the error: %v", err)
	}
}

func TestParseArgsDefaultsFile(t *testing.T) {
	path := writeDefaults(t, "[client]\nhost = filehost\nport = 3307\nuser = fileuser\npassword = filepw\n[mysqldance]\nuser = toolu\n")
	got, err := parseArgs([]string{"--defaults-file", path, "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	s := got.Source
	if s.Host != "filehost" || s.Port != 3307 || s.User != "toolu" || s.Password != "filepw" {
		t.Errorf("Source = %+v", s)
	}
}

func TestParseArgsDefaultsFileFlagsWin(t *testing.T) {
	path := writeDefaults(t, "[client]\nhost = filehost\nport = 3307\nuser = fileuser\nsocket = /file.sock\n")
	// Every spelling of a flag counts, and a flag given with its default value is
	// still given.
	got, err := parseArgs([]string{"--defaults-file", path, "--host", "flaghost", "-P", "3306", "-u", "flagu", "--socket", "/flag.sock", "-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	s := got.Source
	if s.Host != "flaghost" || s.Port != 3306 || s.User != "flagu" || s.Socket != "/flag.sock" {
		t.Errorf("Source = %+v", s)
	}
}

func TestParseArgsDefaultsFilePasswordOrder(t *testing.T) {
	path := writeDefaults(t, "[client]\npassword = filepw\n")
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte("pwfile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "MYSQL_PWD" {
			return "envpw"
		}
		return ""
	}
	for _, tt := range []struct {
		name string
		args []string
		env  func(string) string
		want string
	}{
		{"password file first", []string{"--defaults-file", path, "--password-file", pwFile}, env, "pwfile"},
		{"then MYSQL_PWD", []string{"--defaults-file", path}, env, "envpw"},
		{"then the defaults file", []string{"--defaults-file", path}, noEnv, "filepw"},
	} {
		got, err := parseArgs(append(tt.args, "-o", "out", "d"), tt.env)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got.Source.Password != tt.want {
			t.Errorf("%s: Password = %q, want %q", tt.name, got.Source.Password, tt.want)
		}
	}
}

func TestParseArgsDefaultsFileNotReadByDefault(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".my.cnf"), []byte("[client]\nuser = fromhome\npassword = homepw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	got, err := parseArgs([]string{"-o", "out", "d"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source.User != "" || got.Source.Password != "" {
		t.Errorf("~/.my.cnf was read: %+v", got.Source)
	}
}

func TestParseArgsDefaultsFileErrors(t *testing.T) {
	bad := writeDefaults(t, "[client\n")
	badPort := writeDefaults(t, "[client]\nport = 0\n")
	for name, args := range map[string][]string{
		"missing": {"--defaults-file", filepath.Join(t.TempDir(), "none"), "-o", "out", "d"},
		"format":  {"--defaults-file", bad, "-o", "out", "d"},
		"port":    {"--defaults-file", badPort, "-o", "out", "d"},
	} {
		if _, err := parseArgs(args, noEnv); err == nil {
			t.Errorf("%s: parseArgs must fail", name)
		}
	}
}

func TestParseArgsDefaultsFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits carry no access rules on windows")
	}
	for _, tt := range []struct {
		mode os.FileMode
		warn bool
	}{
		{0o600, false},
		{0o640, true},
		{0o604, true},
	} {
		path := writeDefaults(t, "[client]\npassword = topsecret\n")
		if err := os.Chmod(path, tt.mode); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		got, err := parseArgsTo([]string{"--defaults-file", path, "-o", "out", "d"}, noEnv, &stderr)
		if err != nil {
			t.Fatalf("mode %o: %v", tt.mode, err)
		}
		if got.Source.Password != "topsecret" {
			t.Errorf("mode %o: Password = %q, the run must go on", tt.mode, got.Source.Password)
		}
		out := stderr.String()
		if has := strings.Contains(out, "level=WARN"); has != tt.warn {
			t.Errorf("mode %o: warned = %v, want %v; stderr: %q", tt.mode, has, tt.warn, out)
		}
		if tt.warn && !strings.Contains(out, path) {
			t.Errorf("mode %o: the warning does not name the file: %q", tt.mode, out)
		}
		if strings.Contains(out, "topsecret") {
			t.Errorf("mode %o: the password is in the log: %q", tt.mode, out)
		}
	}
}

func TestSubcommandsReadDefaultsFile(t *testing.T) {
	path := writeDefaults(t, "[client]\nhost = filehost\nport = 3307\nuser = fileuser\npassword = filepw\n")
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	check, err := parseCheck([]string{"--defaults-file", path, "-u", "flagu", "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatalf("parseCheck: %v", err)
	}
	if s := check.Source; s.Host != "filehost" || s.Port != 3307 || s.User != "flagu" || s.Password != "filepw" {
		t.Errorf("check Source = %+v", s)
	}
	scan, err := parseScan([]string{"--defaults-file", path, "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatalf("parseScan: %v", err)
	}
	if s := scan.Source; s.Host != "filehost" || s.User != "fileuser" || s.Password != "filepw" {
		t.Errorf("scan Source = %+v", s)
	}
	scanK, err := parseScanK([]string{"--defaults-file", path, "--mask-rules", rules, "shop"}, noEnv, io.Discard)
	if err != nil {
		t.Fatalf("parseScanK: %v", err)
	}
	if s := scanK.Source; s.Host != "filehost" || s.User != "fileuser" || s.Password != "filepw" {
		t.Errorf("scan-k Source = %+v", s)
	}
	if _, err := parseCheck([]string{"--defaults-file", filepath.Join(t.TempDir(), "none"), "shop"}, noEnv, io.Discard); err == nil {
		t.Error("parseCheck must fail on a missing defaults file")
	}
}

func TestParseArgsDefaultsFileSocketDoesNotOverrideAHostFlag(t *testing.T) {
	path := writeDefaults(t, "[client]\nsocket = /file.sock\nhost = filehost\n")
	for _, tt := range []struct {
		name       string
		args       []string
		wantSocket string
		wantHost   string
	}{
		{"nothing given", nil, "/file.sock", "filehost"},
		{"host given", []string{"-h", "prod"}, "", "prod"},
		{"port given", []string{"-P", "3310"}, "", "filehost"},
		{"socket given", []string{"--socket", "/flag.sock"}, "/flag.sock", "filehost"},
		{"host and socket given", []string{"-h", "prod", "--socket", "/flag.sock"}, "/flag.sock", "prod"},
	} {
		args := append([]string{"--defaults-file", path}, tt.args...)
		got, err := parseArgs(append(args, "-o", "out", "d"), noEnv)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got.Source.Socket != tt.wantSocket || got.Source.Host != tt.wantHost {
			t.Errorf("%s: socket %q host %q, want %q %q", tt.name, got.Source.Socket, got.Source.Host, tt.wantSocket, tt.wantHost)
		}
	}
}

func TestRunDefaultsFileErrorExitCodes(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none")
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	for _, tt := range []struct {
		args []string
		want int
	}{
		{[]string{"--defaults-file", missing, "-o", t.TempDir(), "d"}, 1},
		{[]string{"check", "--defaults-file", missing, "d"}, 2},
		{[]string{"scan-k", "--defaults-file", missing, "--mask-rules", rules, "d"}, 2},
	} {
		if code := run(tt.args, noEnv, io.Discard, io.Discard); code != tt.want {
			t.Errorf("run(%v) = %d, want %d", tt.args[:2], code, tt.want)
		}
	}
}
