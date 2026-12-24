package checkrun

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/finding"
	"mysqldance/internal/source"
)

func sample() []finding.Finding {
	return []finding.Finding{
		{ID: "C14", Severity: finding.Error, Scope: finding.Database, Object: "zeta", Message: "database \"zeta\" not found"},
		{ID: "C02", Severity: finding.Warn, Scope: finding.Server, Message: "plaintext", Recommend: []string{"--ssl-mode required"}},
		{ID: "C14", Severity: finding.Error, Scope: finding.Database, Object: "alpha", Message: "database \"alpha\" not found"},
		{ID: "C01", Severity: finding.OK, Scope: finding.Server, Message: "server version 8.4.13 is read as mysql8"},
		{ID: "C01", Severity: finding.Info, Scope: finding.Server, Message: "a note", Recommend: []string{"--ssl-mode required", "--jobs 1"}},
	}
}

func TestSortOrdersByIDThenObject(t *testing.T) {
	fs := sample()
	Sort(fs)
	var got []string
	for _, f := range fs {
		got = append(got, f.ID+"/"+f.Object)
	}
	// The two C01 results keep their order (the dialect, then the note).
	want := "C01/ C01/ C02/ C14/alpha C14/zeta"
	if strings.Join(got, " ") != want {
		t.Errorf("order %q, want %q", strings.Join(got, " "), want)
	}
	if fs[0].Severity != finding.OK || fs[1].Message != "a note" {
		t.Errorf("equal keys must keep their order: %+v", fs[:2])
	}
}

func TestInspectOptionsForwardsEveryOption(t *testing.T) {
	got := Options{Target: "sqlite", NoScan: true, ReplaceUnmappable: true, CaseSafeNames: true}.inspectOptions()
	want := source.InspectOptions{Target: "sqlite", NoScan: true, ReplaceUnmappable: true, CaseSafeNames: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestExitCode(t *testing.T) {
	at := func(sevs ...finding.Severity) []finding.Finding {
		var fs []finding.Finding
		for _, s := range sevs {
			fs = append(fs, finding.Finding{ID: "C01", Severity: s})
		}
		return fs
	}
	cases := []struct {
		name   string
		fs     []finding.Finding
		failOn finding.Severity
		want   int
	}{
		{"nothing", nil, finding.Error, 0},
		{"ok and info only", at(finding.OK, finding.Info), finding.Error, 0},
		{"warn below the default", at(finding.Warn), finding.Error, 0},
		{"unknown below the default", at(finding.Unknown), finding.Error, 0},
		{"error", at(finding.OK, finding.Error), finding.Error, 1},
		{"fail on warn: warn", at(finding.Warn), finding.Warn, 1},
		{"fail on warn: unknown counts as a warning", at(finding.Unknown), finding.Warn, 1},
		{"fail on warn: info", at(finding.Info, finding.OK), finding.Warn, 0},
		{"fail on warn: error", at(finding.Error), finding.Warn, 1},
	}
	for _, c := range cases {
		if got := ExitCode(c.fs, c.failOn); got != c.want {
			t.Errorf("%s: exit code %d, want %d", c.name, got, c.want)
		}
	}
}

func TestParseFailOn(t *testing.T) {
	for in, want := range map[string]finding.Severity{"error": finding.Error, "warn": finding.Warn} {
		got, err := ParseFailOn(in)
		if err != nil || got != want {
			t.Errorf("ParseFailOn(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "info", "ok", "Error", "fatal"} {
		if _, err := ParseFailOn(bad); err == nil {
			t.Errorf("ParseFailOn(%q) must fail", bad)
		}
	}
}

func TestWriteJSONLines(t *testing.T) {
	var buf bytes.Buffer
	fs := sample()
	Sort(fs)
	if err := WriteJSON(&buf, fs); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(fs) {
		t.Fatalf("%d lines for %d findings:\n%s", len(lines), len(fs), buf.String())
	}
	// The keys and their order are the contract of section 13.5.
	wantFirst := `{"id":"C01","severity":"ok","scope":"server","object":"","message":"server version 8.4.13 is read as mysql8","recommend":[]}`
	if lines[0] != wantFirst {
		t.Errorf("first line\n got %s\nwant %s", lines[0], wantFirst)
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		if _, ok := m["recommend"].([]any); !ok {
			t.Errorf("recommend must be an array, never null: %s", l)
		}
	}
}

func TestWriteJSONIsDeterministic(t *testing.T) {
	var a, b bytes.Buffer
	fs := sample()
	Sort(fs)
	_ = WriteJSON(&a, fs)
	_ = WriteJSON(&b, fs)
	if a.String() != b.String() {
		t.Error("two writes differ")
	}
}

func TestWriteTable(t *testing.T) {
	var buf bytes.Buffer
	fs := sample()
	Sort(fs)
	if err := WriteTable(&buf, fs); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"C01", "ok", "error", "warn", "info", "alpha", "database \"zeta\" not found"} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	// The recommended options end the table, each once and in order.
	i := strings.Index(out, "Recommended options:")
	if i < 0 {
		t.Fatalf("no list of recommended options:\n%s", out)
	}
	tail := out[i:]
	if strings.Count(tail, "--ssl-mode required") != 1 || strings.Index(tail, "--jobs 1") > strings.Index(tail, "--ssl-mode required") {
		t.Errorf("the options must be unique and sorted:\n%s", tail)
	}
	if strings.Contains(out[:i], "Recommended") {
		t.Errorf("the list comes once, at the end")
	}
}

func TestWriteTableKeepsOneRowPerResult(t *testing.T) {
	var buf bytes.Buffer
	fs := []finding.Finding{{ID: "C14", Severity: finding.Error, Scope: finding.Database, Object: "a\tb\nc", Message: "line one\nline two\tcell"}}
	if err := WriteTable(&buf, fs); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Errorf("want one row, got %d lines:\n%q", n, buf.String())
	}
}

func TestWriteTableWithoutRecommendations(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteTable(&buf, []finding.Finding{{ID: "C01", Severity: finding.OK, Scope: finding.Server, Message: "fine"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "Recommended") {
		t.Errorf("no recommendation, no list:\n%s", buf.String())
	}
}

// A name or a value of the database must not reach the terminal as a control or
// format character.
func TestWriteTableEscapesControlCharacters(t *testing.T) {
	const bad = "a\x1b]0;x\x07\u009b\u202e\u2028\x7f\xffz"
	var buf bytes.Buffer
	if err := WriteTable(&buf, []finding.Finding{{ID: "C12", Severity: finding.Warn, Scope: finding.Column,
		Object: bad, Message: bad + "\nnext", Recommend: []string{bad}}}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, c := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\u2028", "\x7f", "\xff"} {
		if strings.Contains(out, c) {
			t.Errorf("%q reached the output: %q", c, out)
		}
	}
	const want = `a\x1b]0;x\x07\u{9b}\u{202e}\u{2028}\x7f\xffz`
	if n := strings.Count(out, want); n != 3 {
		t.Errorf("object, message and recommendation are escaped, got %d in %q", n, out)
	}
	if !strings.Contains(out, want+" next") {
		t.Errorf("a line break is still a space: %q", out)
	}
}
