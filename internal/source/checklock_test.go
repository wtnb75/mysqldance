package source

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
)

func grantLines(lines ...string) lineReader {
	return func(context.Context, string) ([]string, error) { return lines, nil }
}

func TestCoversGlobal(t *testing.T) {
	for _, c := range []struct {
		row  string
		want bool
	}{
		{"GRANT RELOAD ON *.* TO `u`@`%`", true},
		{"GRANT FLUSH_TABLES ON *.* TO `u`@`%`", true},
		{"GRANT ALL PRIVILEGES ON *.* TO 'u'@'%'", true},
		{"GRANT SELECT ON *.* TO `u`@`%`", false},
		// A database grant never carries a global privilege, whatever its pattern.
		{"GRANT ALL PRIVILEGES ON `d`.* TO `u`@`%`", false},
		{"GRANT ALL PRIVILEGES ON `%`.* TO `u`@`%`", false},
		{"GRANT ALL PRIVILEGES ON `mysql`.* TO `u`@`%`", false},
	} {
		set, ok := parseGrants([]string{c.row})
		if !ok {
			t.Fatalf("%s: not understood", c.row)
		}
		if got := set.coversGlobal("RELOAD", "FLUSH_TABLES"); got != c.want {
			t.Errorf("%s: %v, want %v", c.row, got, c.want)
		}
	}
}

func TestLockPrivilegeFinding(t *testing.T) {
	const without = "GRANT SELECT ON *.* TO `u`@`%`"
	const with = "GRANT SELECT, RELOAD ON *.* TO `u`@`%`"
	const myisam = "table `d`.`m` (MyISAM)"
	for _, c := range []struct {
		name      string
		need      lockNeed
		grants    lineReader
		severity  finding.Severity
		recommend []string
		message   []string
	}{
		{"innodb only, one job", lockNeed{jobs: 1}, grantLines(without), finding.OK, nil, []string{"no global read lock"}},
		{"zero jobs is one", lockNeed{}, grantLines(without), finding.OK, nil, nil},
		{"no-lock with a MyISAM table", lockNeed{jobs: 1, noLock: true, nonInnoDB: myisam}, grantLines(without), finding.OK, nil, []string{"--no-lock"}},
		{"two jobs without the privilege", lockNeed{jobs: 2}, grantLines(without), finding.Error,
			[]string{"grant RELOAD on *.*", "--jobs 1"}, []string{"--jobs 2", "RELOAD", "FLUSH_TABLES"}},
		{"MyISAM without the privilege", lockNeed{jobs: 1, nonInnoDB: myisam}, grantLines(without), finding.Error,
			[]string{"grant RELOAD on *.*", "--no-lock"}, []string{myisam, "not InnoDB", "not covered by the consistent snapshot"}},
		{"both", lockNeed{jobs: 4, nonInnoDB: myisam}, grantLines(without), finding.Error,
			[]string{"grant RELOAD on *.*", "--jobs 1 --no-lock"}, []string{"--jobs 4", myisam}},
		{"two jobs with the privilege", lockNeed{jobs: 2}, grantLines(with), finding.OK, nil, []string{"holds"}},
		{"MyISAM with the privilege", lockNeed{jobs: 1, nonInnoDB: myisam}, grantLines(with), finding.OK, nil, []string{"holds"}},
		{"grants of an unknown form", lockNeed{jobs: 2}, grantLines("REVOKE x"), finding.Unknown, nil,
			[]string{"could not", "does not take the lock"}},
		{"SHOW GRANTS refused by the server", lockNeed{jobs: 2}, func(context.Context, string) ([]string, error) {
			return nil, &mysql.MySQLError{Number: 1142, Message: "denied"}
		}, finding.Unknown, nil, []string{"could not"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, err := lockPrivilegeFinding(context.Background(), c.grants, false, c.need)
			if err != nil {
				t.Fatal(err)
			}
			if f.ID != "C03" || f.Scope != finding.Server || f.Object != "" {
				t.Errorf("got %+v", f)
			}
			if f.Severity != c.severity {
				t.Errorf("severity %s, want %s: %s", f.Severity, c.severity, f.Message)
			}
			if !slices.Equal(f.Recommend, c.recommend) {
				t.Errorf("recommend %q, want %q", f.Recommend, c.recommend)
			}
			for _, want := range c.message {
				if !strings.Contains(f.Message, want) {
					t.Errorf("message %q lacks %q", f.Message, want)
				}
			}
		})
	}
}

// A lock that is not needed reads no grants.
func TestLockPrivilegeFindingReadsGrantsOnlyWhenNeeded(t *testing.T) {
	q := func(context.Context, string) ([]string, error) {
		t.Fatal("SHOW GRANTS was sent")
		return nil, nil
	}
	if _, err := lockPrivilegeFinding(context.Background(), q, false, lockNeed{jobs: 1}); err != nil {
		t.Fatal(err)
	}
}

// A failure that is not the server's answer stops the check (exit 2).
func TestLockPrivilegeFindingReturnsConnectionErrors(t *testing.T) {
	broken := errors.New("broken pipe")
	q := func(context.Context, string) ([]string, error) { return nil, broken }
	if _, err := lockPrivilegeFinding(context.Background(), q, false, lockNeed{jobs: 2}); !errors.Is(err, broken) {
		t.Errorf("got %v", err)
	}
}

func TestLockFindingsWithNoLockAreWarnings(t *testing.T) {
	engines := []engineRow{{schema: "d1", table: "m", engine: "MyISAM"}, {schema: "d1", table: "i", engine: "InnoDB"}}
	fs := lockFindings(dialect{}, true, engines)
	if len(fs) != 1 || fs[0].Severity != finding.Warn || fs[0].Object != "d1.m" ||
		!strings.Contains(fs[0].Message, "not covered by the consistent snapshot") || strings.Contains(fs[0].Message, "takes a global read lock") {
		t.Errorf("got %+v", fs)
	}
	if fs := lockFindings(dialect{}, false, engines); len(fs) != 1 || fs[0].Severity != finding.Info {
		t.Errorf("without --no-lock: %+v", fs)
	}
}
