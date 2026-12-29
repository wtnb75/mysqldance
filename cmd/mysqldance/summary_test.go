package main

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	"mysqldance/internal/dump"
	"mysqldance/internal/naming"
)

// sampleSummary has one unit of each status and of the two counting units.
func sampleSummary() dump.Summary {
	return dump.Summary{Units: []dump.UnitSummary{
		{DB: "shop", Kind: naming.KindData, Table: "coupons", Status: dump.StatusAdded, Added: 300, Exact: true, FilesAfter: 1},
		{DB: "shop", Kind: naming.KindData, Table: "orders", Status: dump.StatusChanged, Added: 120, Removed: 5, Exact: true, FilesBefore: 2, FilesAfter: 3},
		{DB: "shop", Kind: naming.KindData, Table: "users", Status: dump.StatusUnchanged, Exact: true, FilesBefore: 1, FilesAfter: 1},
		{DB: "shop", Kind: naming.KindSchema, Status: dump.StatusChanged, Added: 2, Removed: 1, Exact: true, FilesBefore: 1, FilesAfter: 1},
	}}
}

func TestWriteSummaryTable(t *testing.T) {
	var out bytes.Buffer
	if err := writeSummary(&out, summaryTable, sampleSummary()); err != nil {
		t.Fatal(err)
	}
	want := "summary: 2 changed, 1 added, 0 removed, 1 unchanged (files: 3 changed, 2 added, 0 removed)\n" +
		"  added    shop.data.coupons  +300 -0 rows\n" +
		"  changed  shop.data.orders   +120 -5 rows  (2 -> 3 files)\n" +
		"  changed  shop.schema        +2 -1 lines\n"
	if out.String() != want {
		t.Errorf("table =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestWriteSummaryTableWithoutChangeIsOneLine(t *testing.T) {
	s := dump.Summary{Units: []dump.UnitSummary{
		{DB: "shop", Kind: naming.KindSchema, Status: dump.StatusUnchanged, Exact: true, FilesBefore: 1, FilesAfter: 1},
	}}
	var out bytes.Buffer
	if err := writeSummary(&out, summaryTable, s); err != nil {
		t.Fatal(err)
	}
	want := "summary: 0 changed, 0 added, 0 removed, 1 unchanged (files: 0 changed, 0 added, 0 removed)\n"
	if out.String() != want {
		t.Errorf("table = %q, want %q", out.String(), want)
	}
	// Asking for a summary of a dump with no unit at all still prints the total.
	out.Reset()
	if err := writeSummary(&out, summaryTable, dump.Summary{}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "summary: 0 changed, 0 added, 0 removed, 0 unchanged") {
		t.Errorf("empty summary = %q, want a total line", out.String())
	}
}

func TestWriteSummaryTableMarksInexactCounts(t *testing.T) {
	s := dump.Summary{Units: []dump.UnitSummary{
		{DB: "shop", Kind: naming.KindData, Table: "orders", Status: dump.StatusChanged, Added: 7, Removed: 9, Exact: false, FilesBefore: 1, FilesAfter: 1},
	}}
	var out bytes.Buffer
	if err := writeSummary(&out, summaryTable, s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "shop.data.orders  >=+7 >=-9 rows\n") {
		t.Errorf("table = %q, want >= before both counts", out.String())
	}
}

func TestWriteSummaryJSON(t *testing.T) {
	var out bytes.Buffer
	if err := writeSummary(&out, summaryJSON, sampleSummary()); err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"unit","db":"shop","unit":"data","table":"coupons","status":"added","added":300,"removed":0,"unit_of":"rows","files_before":0,"files_after":1,"exact":true}` + "\n" +
		`{"kind":"unit","db":"shop","unit":"data","table":"orders","status":"changed","added":120,"removed":5,"unit_of":"rows","files_before":2,"files_after":3,"exact":true}` + "\n" +
		`{"kind":"unit","db":"shop","unit":"data","table":"users","status":"unchanged","added":0,"removed":0,"unit_of":"rows","files_before":1,"files_after":1,"exact":true}` + "\n" +
		`{"kind":"unit","db":"shop","unit":"schema","status":"changed","added":2,"removed":1,"unit_of":"lines","files_before":1,"files_after":1,"exact":true}` + "\n" +
		`{"kind":"total","units":{"changed":2,"added":1,"removed":0,"unchanged":1},"files":{"changed":3,"added":2,"removed":0,"unchanged":1},"added":422,"removed":6,"exact":true}` + "\n"
	if out.String() != want {
		t.Errorf("json =\n%s\nwant\n%s", out.String(), want)
	}
}

// JSON Lines units are the schema (lines) and a table's data (rows, one line
// per record) (B-301).
func TestWriteSummaryJSONLUnits(t *testing.T) {
	s := dump.Summary{Units: []dump.UnitSummary{
		{DB: "shop", Kind: naming.KindDataJSONL, Table: "orders", Status: dump.StatusChanged, Added: 2, Removed: 1, Exact: true, FilesBefore: 1, FilesAfter: 2},
		{DB: "shop", Kind: naming.KindSchemaJSON, Status: dump.StatusChanged, Added: 1, Removed: 0, Exact: true, FilesBefore: 1, FilesAfter: 1},
	}}
	if got := unitOf(s.Units[0]); got != "rows" {
		t.Errorf("unitOf(data-jsonl) = %q, want rows", got)
	}
	if got := unitOf(s.Units[1]); got != "lines" {
		t.Errorf("unitOf(schema-json) = %q, want lines", got)
	}
	var out bytes.Buffer
	if err := writeSummary(&out, summaryTable, s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"shop.data-jsonl.orders", "+2 -1 rows", "(1 -> 2 files)",
		"shop.schema-json", "+1 -0 lines",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("table = %q, want it to contain %q", out.String(), want)
		}
	}
	out.Reset()
	if err := writeSummary(&out, summaryJSON, s); err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"unit","db":"shop","unit":"data-jsonl","table":"orders","status":"changed","added":2,"removed":1,"unit_of":"rows","files_before":1,"files_after":2,"exact":true}` + "\n" +
		`{"kind":"unit","db":"shop","unit":"schema-json","status":"changed","added":1,"removed":0,"unit_of":"lines","files_before":1,"files_after":1,"exact":true}` + "\n" +
		`{"kind":"total","units":{"changed":2,"added":0,"removed":0,"unchanged":0},"files":{"changed":2,"added":1,"removed":0,"unchanged":0},"added":3,"removed":1,"exact":true}` + "\n"
	if out.String() != want {
		t.Errorf("json =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestWriteSummaryJSONTotalIsInexactIfAnyUnitIs(t *testing.T) {
	s := dump.Summary{Units: []dump.UnitSummary{
		{DB: "a", Kind: naming.KindData, Table: "t", Status: dump.StatusChanged, Added: 1, Removed: 1, Exact: false, FilesBefore: 1, FilesAfter: 1},
		{DB: "a", Kind: naming.KindSchema, Status: dump.StatusUnchanged, Exact: true, FilesBefore: 1, FilesAfter: 1},
	}}
	var out bytes.Buffer
	if err := writeSummary(&out, summaryJSON, s); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, `"exact":false}`) {
		t.Errorf("total = %s, want exact false", last)
	}
}

func TestWriteSummaryJSONKeepsNamesAsTheyAre(t *testing.T) {
	s := dump.Summary{Units: []dump.UnitSummary{
		{DB: "a<b>&", Kind: naming.KindSchema, Status: dump.StatusUnchanged, Exact: true, FilesBefore: 1, FilesAfter: 1},
	}}
	var out bytes.Buffer
	if err := writeSummary(&out, summaryJSON, s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"db":"a<b>&"`) {
		t.Errorf("json = %q, want the name unescaped for HTML", out.String())
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestWriteSummaryReturnsWriteError(t *testing.T) {
	for _, f := range []string{summaryTable, summaryJSON} {
		if err := writeSummary(failWriter{}, f, sampleSummary()); err == nil {
			t.Errorf("format %s: want the write error", f)
		}
	}
}

func TestSummaryFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		enabled bool
		format  string
		usage   bool
	}{
		{"none", nil, false, "", false},
		{"summary", []string{"--summary"}, true, summaryTable, false},
		{"table", []string{"--summary", "--summary-format", "table"}, true, summaryTable, false},
		{"json", []string{"--summary", "--summary-format=json"}, true, summaryJSON, false},
		{"format only", []string{"--summary-format", "json"}, false, "", true},
		{"bad format", []string{"--summary", "--summary-format", "yaml"}, false, "", true},
		{"empty format", []string{"--summary", "--summary-format", ""}, false, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			var cfg summaryConfig
			opt, err := parseArgsInto(append(append([]string{}, tt.args...), "-o", "out", "d"), noEnv, &stderr, &cfg)
			if tt.usage {
				if !errors.Is(err, errUsage) {
					t.Fatalf("err = %v, want a usage error", err)
				}
				if !strings.Contains(stderr.String(), "--summary") {
					t.Errorf("stderr = %q, want a message naming the flag", stderr.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v\n%s", err, stderr.String())
			}
			if cfg.enabled != tt.enabled || cfg.format != tt.format {
				t.Errorf("cfg = %+v, want enabled=%v format=%q", cfg, tt.enabled, tt.format)
			}
			// The callback is set by run, which owns standard output.
			if opt.Summary != nil {
				t.Errorf("parse set Options.Summary; run must set it")
			}
		})
	}
}

func TestSummaryOutPrintsOnce(t *testing.T) {
	var out bytes.Buffer
	s := &summaryOut{w: &out, format: summaryTable}
	s.print(sampleSummary())
	if s.err != nil || !strings.HasPrefix(out.String(), "summary: ") {
		t.Errorf("err = %v, out = %q", s.err, out.String())
	}
}

// A summary that cannot be written does not fail the dump: the files are in
// place already. It is reported on standard error and the exit code is 1.
func TestSummaryExitOnWriteFailure(t *testing.T) {
	s := &summaryOut{w: failWriter{}, format: summaryTable}
	s.print(sampleSummary())
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if code := summaryExit(log, s); code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	for _, want := range []string{"broken pipe", "in place"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log = %q, want %q", logs.String(), want)
		}
	}
}

func TestSummaryExitWithoutSummaryOrFailureIsZero(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if code := summaryExit(log, nil); code != 0 {
		t.Errorf("exit without --summary = %d, want 0", code)
	}
	ok := &summaryOut{w: &bytes.Buffer{}, format: summaryJSON}
	ok.print(sampleSummary())
	if code := summaryExit(log, ok); code != 0 {
		t.Errorf("exit after a written summary = %d, want 0", code)
	}
	if logs.Len() != 0 {
		t.Errorf("log = %q, want nothing", logs.String())
	}
}

// Run can fail after it called the summary callback (--strict-rules, the git
// step). The summary that was lost is reported then too, and the exit code
// stays 1.
func TestFinishRunReportsLostSummaryOnRunError(t *testing.T) {
	s := &summaryOut{w: failWriter{}, format: summaryTable}
	s.print(sampleSummary())
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if code := finishRun(log, dump.ErrUnusedRules, s); code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	for _, want := range []string{"masking rule matched no row", "summary not written"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log = %q, want %q", logs.String(), want)
		}
	}
}

func TestFinishRunWithoutSummary(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if code := finishRun(log, nil, nil); code != 0 {
		t.Errorf("exit = %d, want 0", code)
	}
	if code := finishRun(log, errors.New("boom"), nil); code != 1 {
		t.Errorf("exit on error = %d, want 1", code)
	}
}

// A name with a space or a control character is quoted, so that a unit stays on
// one line and a name cannot forge another line.
func TestWriteSummaryTableQuotesUnsafeNames(t *testing.T) {
	s := dump.Summary{Units: []dump.UnitSummary{
		{DB: "shop", Kind: naming.KindData, Table: "a\n  added    x.data.y  +1 -0 rows", Status: dump.StatusAdded, Added: 1, Exact: true, FilesAfter: 1},
	}}
	var out bytes.Buffer
	if err := writeSummary(&out, summaryTable, s); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "\n"); n != 2 {
		t.Errorf("table has %d lines, want 2:\n%s", n, out.String())
	}
	if !strings.Contains(out.String(), `"shop.data.a\n  added`) {
		t.Errorf("table = %q, want the name quoted", out.String())
	}
}

// A write to a pipe whose reader has gone fails with an error the callback keeps
// (run catches SIGPIPE for standard output, so the process is not killed first).
func TestSummaryOutKeepsErrorOfClosedPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	_ = r.Close()
	s := &summaryOut{w: w, format: summaryJSON}
	s.print(sampleSummary())
	if s.err == nil {
		t.Error("want the error of the closed pipe")
	}
}
