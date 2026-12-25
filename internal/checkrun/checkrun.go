// Package checkrun runs mysqldance check: it asks the source server the checks of
// design document section 13, and writes the results as a table or as JSON
// Lines, with the exit code of section 13.5. It never writes a file and sends
// the server only the statements that section 13.6 allows.
package checkrun

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"text/tabwriter"

	"mysqldance/internal/finding"
	"mysqldance/internal/source"
)

// Options is what check runs with.
type Options struct {
	Source source.Config
	DBs    []string
	Log    *slog.Logger
	// Target is the --target of the dump that check asks about (mysql, sqlite,
	// postgres, cockroachdb or d1; empty means mysql). NoScan leaves out the checks that read rows.
	// ReplaceUnmappable is the --replace-unmappable of that dump, and
	// CaseSafeNames its --case-safe-names.
	Target            string
	NoScan            bool
	ReplaceUnmappable bool
	CaseSafeNames     bool
	// Sent, when set, gets every statement that was sent (for tests).
	Sent func(query string)
}

// Run asks the server and returns the results in the order of Sort. The error
// means the check could not run (no connection, a failed login, a failed query);
// a problem it found is a result.
func Run(ctx context.Context, opt Options) ([]finding.Finding, error) {
	cfg := opt.Source
	cfg.Log = opt.Log
	fs, err := source.InspectWith(ctx, cfg, opt.DBs, opt.inspectOptions())
	if err != nil {
		return nil, err
	}
	cfs, err := conversionFindings(ctx, cfg, opt, fs)
	if err != nil {
		return nil, err
	}
	fs = append(fs, cfs...)
	Sort(fs)
	return fs, nil
}

// inspectOptions is what opt says about the dump, as source takes it.
func (o Options) inspectOptions() source.InspectOptions {
	return source.InspectOptions{Target: o.Target, NoScan: o.NoScan, ReplaceUnmappable: o.ReplaceUnmappable, CaseSafeNames: o.CaseSafeNames, Sent: o.Sent}
}

// Sort orders the results by check ID, then by the object (database, table,
// column). Results with the same key keep the order they were found in, so the
// output depends on the server only.
func Sort(fs []finding.Finding) {
	slices.SortStableFunc(fs, func(a, b finding.Finding) int {
		if c := strings.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return strings.Compare(a.Object, b.Object)
	})
}

// ParseFailOn reads the value of --fail-on: error or warn.
func ParseFailOn(s string) (finding.Severity, error) {
	switch sev := finding.Severity(s); sev {
	case finding.Error, finding.Warn:
		return sev, nil
	}
	return "", fmt.Errorf("--fail-on must be error or warn, not %q", s)
}

// ExitCode is the exit code of a check that ran (design document, section 13.5):
// 1 when a result is at failOn or above, else 0. error is above warn; an unknown
// (a check that could not decide) counts as a warning, so --fail-on warn stops on
// it and the default does not.
func ExitCode(fs []finding.Finding, failOn finding.Severity) int {
	for _, f := range fs {
		switch f.Severity {
		case finding.Error:
			return 1
		case finding.Warn, finding.Unknown:
			if failOn == finding.Warn {
				return 1
			}
		}
	}
	return 0
}

// jsonLine is a result as one line of JSON; the order of the fields is the
// order of the keys in section 13.5.
type jsonLine struct {
	ID        string   `json:"id"`
	Severity  string   `json:"severity"`
	Scope     string   `json:"scope"`
	Object    string   `json:"object"`
	Message   string   `json:"message"`
	Recommend []string `json:"recommend"`
}

// WriteJSON writes one JSON object per result, one per line.
func WriteJSON(w io.Writer, fs []finding.Finding) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, f := range fs {
		rec := f.Recommend
		if rec == nil {
			rec = []string{}
		}
		line := jsonLine{f.ID, string(f.Severity), string(f.Scope), f.Object, f.Message, rec}
		if err := enc.Encode(line); err != nil {
			return err
		}
	}
	return nil
}

// oneLine turns the characters that would split a row of the table into spaces.
var oneLine = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")

// printable is s as WriteTable writes it: on one line, and with nothing that a
// terminal would act on (names and messages hold text of the database).
func printable(s string) string { return finding.Escape(oneLine.Replace(s)) }

// WriteTable writes a table of the results, one line each, then the options
// they recommend, each once, in order.
func WriteTable(w io.Writer, fs []finding.Finding) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	var recommend []string
	for _, f := range fs {
		object := f.Object
		if object == "" {
			object = "-"
		}
		// A name or a message with a tab or a line break must not split a row.
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.ID, f.Severity, f.Scope, printable(object), printable(f.Message)); err != nil {
			return err
		}
		recommend = append(recommend, f.Recommend...)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	slices.Sort(recommend)
	recommend = slices.Compact(recommend)
	if len(recommend) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nRecommended options:"); err != nil {
		return err
	}
	for _, r := range recommend {
		if _, err := fmt.Fprintf(w, "  %s\n", printable(r)); err != nil {
			return err
		}
	}
	return nil
}
