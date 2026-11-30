package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// The groups of an option file that --defaults-file reads. They are read in this
// order, so a value in the later group wins (B-133).
const (
	defaultsGroupClient = "client"
	defaultsGroupTool   = "mysqldance"
)

// defaultsValues are the connection settings an option file holds. The has*
// fields tell a value that was given, even an empty one, from one that was not.
type defaultsValues struct {
	host, user, password, socket string
	port                         int

	hasHost, hasUser, hasPassword, hasSocket, hasPort bool
}

// overlay returns v with the values that o holds written over it.
func (v defaultsValues) overlay(o defaultsValues) defaultsValues {
	if o.hasHost {
		v.host, v.hasHost = o.host, true
	}
	if o.hasUser {
		v.user, v.hasUser = o.user, true
	}
	if o.hasPassword {
		v.password, v.hasPassword = o.password, true
	}
	if o.hasSocket {
		v.socket, v.hasSocket = o.socket, true
	}
	if o.hasPort {
		v.port, v.hasPort = o.port, true
	}
	return v
}

// set records a value of a known key. The other keys are ignored, so a file made
// for the mysql client can be shared.
func (v *defaultsValues) set(key, val string) error {
	switch key {
	case "host":
		if val == "" {
			return fmt.Errorf("host must not be empty")
		}
		v.host, v.hasHost = val, true
	case "user":
		v.user, v.hasUser = val, true
	case "password":
		v.password, v.hasPassword = val, true
	case "socket":
		v.socket, v.hasSocket = val, true
	case "port":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 65535 || strings.Trim(val, "0123456789") != "" {
			// The value is not repeated: it is a number here, but the error text
			// must never carry what a key of a file may hold.
			return fmt.Errorf("port must be a number between 1 and 65535")
		}
		v.port, v.hasPort = n, true
	}
	return nil
}

// parseDefaults reads the subset of the MySQL option file format that
// --defaults-file supports: [group] headers, key = value lines, # and ; comment
// lines, and values in single or double quotes. Only the groups client and
// mysqldance are read, and the later group wins. !include and !includedir lines
// are skipped. Keys are case-sensitive, as in MySQL, and - and _ are the same in them.
// An error names the line, never what the line holds: it may be a password.
func parseDefaults(r io.Reader) (defaultsValues, error) {
	var client, tool defaultsValues
	var cur *defaultsValues // nil: a group that is not read
	inGroup := false
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		text := sc.Text()
		if n == 1 {
			// Windows editors may write a byte order mark.
			text = strings.TrimPrefix(text, "\ufeff")
		}
		line := strings.TrimSpace(text)
		switch {
		case line == "", line[0] == '#', line[0] == ';':
			continue
		case isIncludeLine(line):
			continue
		case line[0] == '[':
			end := strings.IndexByte(line, ']')
			if end < 0 {
				return defaultsValues{}, fmt.Errorf("line %d: group header has no closing ]", n)
			}
			if rest := strings.TrimSpace(line[end+1:]); rest != "" && rest[0] != '#' {
				return defaultsValues{}, fmt.Errorf("line %d: text after the group header", n)
			}
			inGroup = true
			switch strings.TrimSpace(line[1:end]) {
			case defaultsGroupClient:
				cur = &client
			case defaultsGroupTool:
				cur = &tool
			default:
				cur = nil
			}
			continue
		case !inGroup:
			return defaultsValues{}, fmt.Errorf("line %d: option before any [group]", n)
		}
		key, val, hasEq := strings.Cut(line, "=")
		key = strings.ReplaceAll(strings.TrimSpace(key), "-", "_")
		if !hasEq {
			// A bare key such as skip-ssl; a comment may follow it.
			key, _, _ = strings.Cut(key, "#")
			key = strings.TrimSpace(key)
		}
		if cur == nil {
			continue
		}
		if !hasEq {
			if isDefaultsKey(key) {
				return defaultsValues{}, fmt.Errorf("line %d: %s needs a value", n, key)
			}
			if strings.ContainsAny(key, " \t") {
				// A bare option is one word, such as skip-ssl; "password secret"
				// is a line that lost its =.
				return defaultsValues{}, fmt.Errorf("line %d: not an option of the form key = value", n)
			}
			continue
		}
		v, err := unquoteDefaultsValue(val)
		if err != nil {
			return defaultsValues{}, fmt.Errorf("line %d: %s: %w", n, key, err)
		}
		if err := cur.set(key, v); err != nil {
			return defaultsValues{}, fmt.Errorf("line %d: %w", n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return defaultsValues{}, err
	}
	return client.overlay(tool), nil
}

// isIncludeLine reports whether line is an !include or !includedir directive.
// They are skipped, not followed; a line that only starts like one is not.
func isIncludeLine(line string) bool {
	for _, d := range []string{"!includedir", "!include"} {
		if rest, ok := strings.CutPrefix(line, d); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			return true
		}
	}
	return false
}

// isDefaultsKey reports whether key is one that set stores.
func isDefaultsKey(key string) bool {
	switch key {
	case "host", "user", "password", "socket", "port":
		return true
	}
	return false
}

// defaultsEscapes are the backslash sequences MySQL reads in a value, in quotes
// or not. Any other backslash is kept, with the character after it.
var defaultsEscapes = map[byte]byte{'n': '\n', 't': '\t', 'r': '\r', 'b': '\b', 's': ' ', '\\': '\\', '"': '"', '\'': '\''}

// unquoteDefaultsValue returns the value of a line: the text in quotes, or the
// text up to a comment that starts with a space or tab and #. Backslash
// sequences (see defaultsEscapes) are read in both forms.
func unquoteDefaultsValue(val string) (string, error) {
	val = strings.TrimSpace(val)
	var q byte // 0: not in quotes
	start := 0
	if val != "" && (val[0] == '"' || val[0] == '\'') {
		q, start = val[0], 1
	}
	var b strings.Builder
	for i := start; i < len(val); i++ {
		c := val[i]
		switch {
		case c == '\\' && i+1 < len(val):
			if r, ok := defaultsEscapes[val[i+1]]; ok {
				b.WriteByte(r)
			} else {
				b.WriteByte(c)
				b.WriteByte(val[i+1])
			}
			i++
		case q != 0 && c == q:
			if rest := strings.TrimSpace(val[i+1:]); rest != "" && rest[0] != '#' {
				return "", fmt.Errorf("text after the closing quote")
			}
			return b.String(), nil
		case q == 0 && c == '#' && (i == 0 || val[i-1] == ' ' || val[i-1] == '\t'):
			return strings.TrimSpace(b.String()), nil
		default:
			b.WriteByte(c)
		}
	}
	if q != 0 {
		return "", fmt.Errorf("quote is not closed")
	}
	return strings.TrimSpace(b.String()), nil
}

// connTargets are the variables of a command line that an option file can fill.
type connTargets struct {
	host, user, socket *string
	port               *int
}

// defaultsResult is what reading --defaults-file leaves for the caller after the
// settings are applied: the password, the last candidate, and the warning to log
// once the logger exists.
type defaultsResult struct {
	password string
	warn     string
}

// applyDefaultsFile reads the option file and writes its host, port, user and
// socket into the targets, except those the command line gave (the flag counts
// as given even when it holds the default value). With an empty path it does
// nothing: ~/.my.cnf is never read on its own, so the output does not depend on
// the machine the tool runs on.
func applyDefaultsFile(fs *flag.FlagSet, path string, t connTargets) (defaultsResult, error) {
	if path == "" {
		return defaultsResult{}, nil
	}
	b, warn, err := readFileChecked(path, "defaults file")
	if err != nil {
		return defaultsResult{}, fmt.Errorf("read defaults file: %w", err)
	}
	v, err := parseDefaults(bytes.NewReader(b))
	if err != nil {
		return defaultsResult{}, fmt.Errorf("defaults file %q: %w", path, err)
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if v.hasHost && !given["h"] && !given["host"] {
		*t.host = v.host
	}
	if v.hasPort && !given["P"] && !given["port"] {
		*t.port = v.port
	}
	if v.hasUser && !given["u"] && !given["user"] {
		*t.user = v.user
	}
	// A socket wins over host and port when the connection is made, so the file's
	// one must not take over from a host or a port given on the command line.
	if v.hasSocket && !given["socket"] && !given["h"] && !given["host"] && !given["P"] && !given["port"] {
		*t.socket = v.socket
	}
	return defaultsResult{password: v.password, warn: warn}, nil
}

// readFileChecked reads a file that may hold a secret. It returns a warning, not
// an error, when group or others can read the file. The mode is taken from the
// opened file, so it is the one of the bytes read. Windows mode bits carry no
// access rules, so nothing is checked there. The warning never carries the
// contents. kind names the file in the warning.
func readFileChecked(path, kind string) (data []byte, warn string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = f.Close() }()
	if runtime.GOOS != "windows" {
		// Read bits only (B-024); a failed Stat skips the check, the read below still runs.
		if fi, err := f.Stat(); err == nil {
			if perm := fi.Mode().Perm(); perm&0o044 != 0 {
				warn = fmt.Sprintf("%s %q is readable by group or others (mode %04o); "+
					"restrict it, for example with chmod 600", kind, path, perm)
			}
		}
	}
	data, err = io.ReadAll(f)
	return data, warn, err
}
