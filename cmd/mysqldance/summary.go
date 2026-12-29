package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"mysqldance/internal/dump"
	"mysqldance/internal/naming"
)

// Formats of --summary-format (design 15.3).
const (
	summaryTable = "table"
	summaryJSON  = "json"
)

// summaryConfig is what the flags ask of the summary. run turns it into a
// summaryOut once it knows standard output.
type summaryConfig struct {
	enabled bool
	format  string
}

// summaryOut receives the summary of dump.Run (Options.Summary) and writes it
// to standard output. The callback cannot return an error, so a failed write is
// kept in err for run to report after dump.Run has returned (design 15.6).
type summaryOut struct {
	w      io.Writer
	format string
	err    error
}

func (s *summaryOut) print(sum dump.Summary) {
	s.err = writeSummary(s.w, s.format, sum)
}

// summaryExit logs a summary that could not be written and returns the exit
// code for it: 1 then, else 0. The callback runs after the commit, so the files
// are in place and this does not make the dump a failed one, but it is not
// hidden either. It is also called when Run failed later (finishRun), where the
// exit code is 1 anyway. s is nil when --summary was not given.
func summaryExit(log *slog.Logger, s *summaryOut) int {
	if s == nil || s.err == nil {
		return 0
	}
	log.Error("summary not written", "dump", "complete and in place", "error", s.err)
	return 1
}

// writeSummary writes the summary in one Write, so a failure leaves no half of a
// table the caller would have to know about.
func writeSummary(w io.Writer, format string, sum dump.Summary) error {
	var buf bytes.Buffer
	var err error
	if format == summaryJSON {
		err = formatSummaryJSON(&buf, sum)
	} else {
		formatSummaryTable(&buf, sum)
	}
	if err != nil {
		return err
	}
	_, err = w.Write(buf.Bytes())
	return err
}

// summaryTotals is the sum over the units. A changed unit counts its files that
// exist on both sides as changed and the difference as added or removed: the
// unit is all that is compared, not each part.
type summaryTotals struct {
	units, files map[dump.UnitStatus]int
	added        int64
	removed      int64
	exact        bool
}

func totalsOf(sum dump.Summary) summaryTotals {
	t := summaryTotals{units: map[dump.UnitStatus]int{}, files: map[dump.UnitStatus]int{}, exact: true}
	for _, u := range sum.Units {
		t.units[u.Status]++
		t.added += u.Added
		t.removed += u.Removed
		t.exact = t.exact && u.Exact
		switch u.Status {
		case dump.StatusAdded:
			t.files[dump.StatusAdded] += u.FilesAfter
		case dump.StatusRemoved:
			t.files[dump.StatusRemoved] += u.FilesBefore
		case dump.StatusUnchanged:
			t.files[dump.StatusUnchanged] += u.FilesAfter
		case dump.StatusChanged:
			t.files[dump.StatusChanged] += min(u.FilesBefore, u.FilesAfter)
			t.files[dump.StatusAdded] += max(u.FilesAfter-u.FilesBefore, 0)
			t.files[dump.StatusRemoved] += max(u.FilesBefore-u.FilesAfter, 0)
		}
	}
	return t
}

// unitName is db.schema or db.data.table: the kind, and the table for a data
// unit (the file name for a unit of an unknown kind of name). A name with a space or a character that does not print is quoted, so a
// unit stays on one line of the table and a name cannot forge another line.
func unitName(u dump.UnitSummary) string {
	name := u.DB + "." + string(u.Kind)
	if u.Table != "" {
		name += "." + u.Table
	}
	if strings.IndexFunc(name, func(r rune) bool { return r == ' ' || !unicode.IsPrint(r) }) >= 0 {
		return strconv.Quote(name)
	}
	return name
}

func unitOf(u dump.UnitSummary) string {
	if u.Kind == naming.KindData || u.Kind == naming.KindDataJSONL {
		return "rows"
	}
	return "lines"
}

func formatSummaryTable(buf *bytes.Buffer, sum dump.Summary) {
	t := totalsOf(sum)
	fmt.Fprintf(buf, "summary: %d changed, %d added, %d removed, %d unchanged (files: %d changed, %d added, %d removed)\n",
		t.units[dump.StatusChanged], t.units[dump.StatusAdded], t.units[dump.StatusRemoved], t.units[dump.StatusUnchanged],
		t.files[dump.StatusChanged], t.files[dump.StatusAdded], t.files[dump.StatusRemoved])
	width := 0
	for _, u := range sum.Units {
		if u.Status != dump.StatusUnchanged {
			width = max(width, utf8.RuneCountInString(unitName(u)))
		}
	}
	for _, u := range sum.Units {
		if u.Status == dump.StatusUnchanged {
			continue
		}
		counts := fmt.Sprintf("+%d -%d %s", u.Added, u.Removed, unitOf(u))
		switch {
		case u.Unread:
			counts = "(not read)"
		case !u.Exact:
			// The counts overstate the difference (design 15.4).
			counts = fmt.Sprintf(">=+%d >=-%d %s", u.Added, u.Removed, unitOf(u))
		}
		fmt.Fprintf(buf, "  %-7s  %-*s  %s", u.Status, width, unitName(u), counts)
		if u.Status == dump.StatusChanged && u.FilesBefore != u.FilesAfter {
			fmt.Fprintf(buf, "  (%d -> %d files)", u.FilesBefore, u.FilesAfter)
		}
		buf.WriteByte('\n')
	}
}

type jsonUnit struct {
	Kind        string `json:"kind"`
	DB          string `json:"db"`
	Unit        string `json:"unit"`
	Table       string `json:"table,omitempty"`
	Status      string `json:"status"`
	Added       int64  `json:"added"`
	Removed     int64  `json:"removed"`
	UnitOf      string `json:"unit_of"`
	FilesBefore int    `json:"files_before"`
	FilesAfter  int    `json:"files_after"`
	Exact       bool   `json:"exact"`
	Unread      bool   `json:"unread,omitempty"`
}

type jsonCounts struct {
	Changed   int `json:"changed"`
	Added     int `json:"added"`
	Removed   int `json:"removed"`
	Unchanged int `json:"unchanged"`
}

type jsonTotal struct {
	Kind    string     `json:"kind"`
	Units   jsonCounts `json:"units"`
	Files   jsonCounts `json:"files"`
	Added   int64      `json:"added"`
	Removed int64      `json:"removed"`
	Exact   bool       `json:"exact"`
}

func countsOf(m map[dump.UnitStatus]int) jsonCounts {
	return jsonCounts{m[dump.StatusChanged], m[dump.StatusAdded], m[dump.StatusRemoved], m[dump.StatusUnchanged]}
}

// formatSummaryJSON writes one line per unit, unchanged ones too, and a total.
// No time and no duration: the output is the same for the same difference.
func formatSummaryJSON(buf *bytes.Buffer, sum dump.Summary) error {
	enc := json.NewEncoder(buf)
	// Names are written as they are, not with <, > and & escaped for HTML.
	enc.SetEscapeHTML(false)
	for _, u := range sum.Units {
		line := jsonUnit{
			Kind: "unit", DB: u.DB, Unit: string(u.Kind), Status: string(u.Status),
			Added: u.Added, Removed: u.Removed, UnitOf: unitOf(u),
			FilesBefore: u.FilesBefore, FilesAfter: u.FilesAfter, Exact: u.Exact,
			// Empty, and left out, for the kinds that are one file of a database.
			Table: u.Table, Unread: u.Unread,
		}
		if err := enc.Encode(line); err != nil {
			return err
		}
	}
	t := totalsOf(sum)
	return enc.Encode(jsonTotal{
		Kind: "total", Units: countsOf(t.units), Files: countsOf(t.files),
		Added: t.added, Removed: t.removed, Exact: t.exact,
	})
}
