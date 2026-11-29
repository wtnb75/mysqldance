package dump

import (
	"strings"
	"testing"

	"mysqldance/internal/finding"
	"mysqldance/internal/naming"
)

func TestClaimFindingsReturnsAll(t *testing.T) {
	seen := map[string]string{}
	if fs := claimFindings(seen, "a.sql", "table a"); len(fs) != 0 {
		t.Fatalf("first claim: %+v", fs)
	}
	// Over the length limit and equal to a.sql ignoring case: both are reported.
	long := strings.Repeat("A", naming.MaxFileNameBytes+1)
	seen[strings.ToLower(long)] = "table long"
	fs := claimFindings(seen, long, "table LONG")
	if len(fs) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(fs), fs)
	}
	for _, f := range fs {
		if f.ID != "C15" || f.Severity != finding.Error {
			t.Errorf("finding = %+v, want C15 error", f)
		}
	}
	if !strings.Contains(fs[0].Message, "over the") || !strings.Contains(fs[1].Message, "collides case-insensitively") {
		t.Errorf("messages = %q, %q; want the length first, then the collision", fs[0].Message, fs[1].Message)
	}
}

func TestClaimFindingsCollision(t *testing.T) {
	seen := map[string]string{}
	claimFindings(seen, "t.sql", "table t")
	fs := claimFindings(seen, "T.sql", "table T")
	if len(fs) != 1 || fs[0].Object != "T.sql" {
		t.Fatalf("findings = %+v, want one collision on T.sql", fs)
	}
	// The dump's wrapper returns the same message as before.
	err := claim(map[string]string{"t.sql": "table t"}, "T.sql", "table T")
	want := "output file T.sql for table T collides case-insensitively with the file for table t"
	if err == nil || err.Error() != want {
		t.Errorf("claim error = %v, want %q", err, want)
	}
}
