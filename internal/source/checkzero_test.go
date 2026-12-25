package source

import (
	"strings"
	"testing"

	"mysqldance/internal/finding"
)

func TestZeroDateQueryCountsEveryColumnInOnePass(t *testing.T) {
	s := &Snapshot{name: "shop"}
	q := s.zeroDateQuery("orders", []string{"d", "dt"})
	want := "SELECT COALESCE(SUM(`d` < '0001-01-01' OR DAY(`d`) = 0 OR MONTH(`d`) = 0), 0)," +
		" COALESCE(SUM(`dt` < '0001-01-01' OR DAY(`dt`) = 0 OR MONTH(`dt`) = 0), 0) FROM `shop`.`orders`"
	if q != want {
		t.Errorf("query:\n got %s\nwant %s", q, want)
	}
	if strings.Count(q, "FROM") != 1 {
		t.Errorf("one scan of the table, got %q", q)
	}
	if err := checkReadOnlyStatement(q); err != nil {
		t.Errorf("the query must pass the guard: %v", err)
	}
}

func TestZeroDateFindingSeverityFollowsTheTarget(t *testing.T) {
	for _, tt := range []struct {
		target string
		want   finding.Severity
	}{
		{"", finding.Info},
		{TargetMySQL, finding.Info},
		{TargetSQLite, finding.Info},
		{TargetPostgres, finding.Error},
		{TargetCockroachDB, finding.Error},
		{TargetD1, finding.Info},
	} {
		f := zeroDateFinding("t", "d", 3, InspectOptions{Target: tt.target})
		if f.ID != "C09" || f.Severity != tt.want || f.Scope != finding.Column || f.Object != "t.d" || !strings.Contains(f.Message, "3 value(s)") {
			t.Errorf("target %q: %+v", tt.target, f)
		}
		if tt.want == finding.Error && !strings.Contains(f.Message, "with --target "+tt.target+" stops") {
			t.Errorf("target %q: message %q does not name it", tt.target, f.Message)
		}
		if (tt.want == finding.Error) != (len(f.Recommend) > 0) {
			t.Errorf("target %q: recommend %v", tt.target, f.Recommend)
		}
	}
}

func TestZeroDateSettingFinding(t *testing.T) {
	for _, tt := range []struct {
		name           string
		explicit, mode string
		ok, want       bool
	}{
		{"5.6 default", "OFF", "NO_ENGINE_SUBSTITUTION", true, true},
		{"off as 0", "0", "", true, true},
		{"strict mode", "OFF", "STRICT_TRANS_TABLES,NO_ZERO_DATE", true, false},
		{"explicit on", "ON", "NO_ENGINE_SUBSTITUTION", true, false},
		{"no variable", "", "NO_ENGINE_SUBSTITUTION", false, false},
	} {
		f, got := zeroDateSettingFinding(tt.explicit, tt.mode, tt.ok)
		if got != tt.want {
			t.Errorf("%s: found %v, want %v", tt.name, got, tt.want)
		}
		if got && (f.ID != "C09" || f.Severity != finding.Info || f.Scope != finding.Server) {
			t.Errorf("%s: %+v", tt.name, f)
		}
	}
}

func TestNoScanFindingIsOneInfo(t *testing.T) {
	f := noScanFinding(InspectOptions{NoScan: true})
	if f.ID != "C09" || f.Severity != finding.Info || f.Scope != finding.Server || !strings.Contains(f.Message, "--no-scan") {
		t.Errorf("%+v", f)
	}
	// C11 reads the rows with --target postgres only, so only there does
	// --no-scan leave something of it out.
	for target, want := range map[string]bool{"": false, TargetSQLite: false, TargetPostgres: true, TargetCockroachDB: true, TargetD1: false} {
		m := noScanFinding(InspectOptions{Target: target, NoScan: true}).Message
		if strings.Contains(m, "C11") != want {
			t.Errorf("target %q: %s", target, m)
		}
	}
}

func TestIsDateColumn(t *testing.T) {
	for dt, want := range map[string]bool{"date": true, "DATETIME": true, "timestamp": true, "time": false, "year": false, "varchar": false} {
		if got := isDateColumn(dt); got != want {
			t.Errorf("isDateColumn(%q) = %v", dt, got)
		}
	}
}
