package dump

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/finding"
	"mysqldance/internal/source"
	"mysqldance/internal/writer"
)

// check answers for the dump with the same options (B-236): an info where the
// dump keeps the bytes, an error where it stops, and with --replace-unmappable a
// warning with the count that the dump warns of.
func TestCheckUnassignedCodesAgreesWithTheDumpOnAServer(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET cp932)",
		"INSERT INTO t VALUES (1, 'a'), (2, _cp932 X'8540'), (3, _cp932 X'3F'), (4, _cp932 X'61854062'),"+
			" (5, NULL), (6, _cp932 X'82A0'), (7, _cp932 X'8540')",
	)
	const count = 3
	for _, tt := range []struct {
		target  string
		replace bool
		sev     finding.Severity
		stops   bool
	}{
		{source.TargetMySQL, false, finding.Info, false},
		{source.TargetSQLite, false, finding.Error, true},
		{source.TargetSQLite, true, finding.Warn, false},
		{source.TargetD1, false, finding.Error, true},
		{source.TargetD1, true, finding.Warn, false},
		{source.TargetPostgres, false, finding.Error, true},
		{source.TargetPostgres, true, finding.Warn, false},
	} {
		t.Run(fmt.Sprintf("%s_replace_%v", tt.target, tt.replace), func(t *testing.T) {
			fs, err := source.InspectWith(context.Background(), e.cfg, []string{db},
				source.InspectOptions{Target: tt.target, ReplaceUnmappable: tt.replace})
			if err != nil {
				t.Fatal(err)
			}
			var got []finding.Finding
			for _, f := range fs {
				if f.ID == "C17" {
					got = append(got, f)
				}
			}
			if len(got) != 1 || got[0].Severity != tt.sev || got[0].Object != db+".t.v" ||
				!strings.Contains(got[0].Message, fmt.Sprintf("%d value(s)", count)) {
				t.Fatalf("%+v", got)
			}

			var log bytes.Buffer
			opt := Options{Source: e.cfg, DBs: []string{db}, OutDir: t.TempDir(), Log: testLogger(&log)}
			switch tt.target {
			case source.TargetSQLite:
				opt.Writer = writer.NewSQLite(datafile.Options{}).WithReplaceUnmappable(tt.replace)
			case source.TargetD1:
				opt.Writer = writer.NewD1(datafile.Options{}).WithReplaceUnmappable(tt.replace)
			case source.TargetPostgres:
				opt.Writer = writer.NewPostgres(datafile.Options{}).WithReplaceUnmappable(tt.replace)
			}
			err = Run(context.Background(), opt)
			if tt.stops {
				if err == nil || !strings.Contains(err.Error(), "character set cp932") {
					t.Fatalf("the dump did not stop on the value: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.replace {
				want := fmt.Sprintf("column `v` has %d values", count)
				if !strings.Contains(log.String(), want) {
					t.Errorf("the dump does not warn of %q:\n%s", want, log.String())
				}
			}
		})
	}
}
