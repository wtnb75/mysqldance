package source

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// fakeServer answers statements from a table; a statement that is not in it
// fails with the server's error 1064, and one in errs fails with that error.
type fakeServer struct {
	rows  map[string][]string
	errs  map[string]error
	asked []string
}

func (f *fakeServer) query(_ context.Context, q string) ([]string, error) {
	f.asked = append(f.asked, q)
	if err, ok := f.errs[q]; ok {
		return nil, err
	}
	if rows, ok := f.rows[q]; ok {
		return rows, nil
	}
	return nil, &mysql.MySQLError{Number: 1064, Message: "unknown statement " + q}
}

const (
	ownGrants = "SHOW GRANTS FOR CURRENT_USER()"
	curRole   = "SELECT CURRENT_ROLE()"
)

func TestResolveGrantsRoles(t *testing.T) {
	roleRow := "GRANT `mr`@`%` TO `u`@`%`"
	own := []string{"GRANT USAGE ON *.* TO `u`@`%`", "GRANT SELECT ON `probe`.* TO `u`@`%`", roleRow}
	cases := []struct {
		name    string
		maria   bool
		rows    map[string][]string
		errs    map[string]error
		wantOK  bool
		covers  bool
		reason  string
		wantQ   []string
		wantErr bool
	}{
		{
			name:   "no role in effect: the role holds the privilege, which is not counted",
			rows:   map[string][]string{ownGrants: own, curRole: {"NONE"}},
			wantOK: true, covers: false,
		},
		{
			name:   "MariaDB: no role in effect (NULL)",
			maria:  true,
			rows:   map[string][]string{ownGrants: own, curRole: {""}},
			wantOK: true, covers: false,
		},
		{
			name: "MySQL 8: USING the active roles adds their privileges",
			rows: map[string][]string{
				ownGrants: own,
				curRole:   {"`mr`@`%`"},
				ownGrants + " USING `mr`@`%`": {
					"GRANT USAGE ON *.* TO `u`@`%`",
					"GRANT SELECT, TRIGGER ON *.* TO `u`@`%`",
					roleRow,
				},
			},
			wantOK: true, covers: true,
		},
		{
			name: "MySQL 8: several active roles",
			rows: map[string][]string{
				ownGrants: own,
				curRole:   {"`a`@`%`,`b``c`@`h`"},
				ownGrants + " USING `a`@`%`, `b``c`@`h`": {
					"GRANT TRIGGER ON *.* TO `u`@`%`",
					roleRow,
				},
			},
			wantOK: true, covers: true,
		},
		{
			name:  "MariaDB: SHOW GRANTS FOR the active role",
			maria: true,
			rows: map[string][]string{
				ownGrants:              own,
				curRole:                {"mr"},
				"SHOW GRANTS FOR `mr`": {"GRANT TRIGGER ON *.* TO `mr`"},
			},
			wantOK: true, covers: true,
		},
		{
			name:  "MariaDB: nested roles are followed",
			maria: true,
			rows: map[string][]string{
				ownGrants:              own,
				curRole:                {"r1"},
				"SHOW GRANTS FOR `r1`": {"GRANT USAGE ON *.* TO `r1`", "GRANT `r2` TO `r1`"},
				"SHOW GRANTS FOR `r2`": {"GRANT TRIGGER ON *.* TO `r2`"},
			},
			wantOK: true, covers: true,
		},
		{
			name:  "MariaDB: a loop of roles ends",
			maria: true,
			rows: map[string][]string{
				ownGrants:              own,
				curRole:                {"r1"},
				"SHOW GRANTS FOR `r1`": {"GRANT USAGE ON *.* TO `r1`", "GRANT `r2` TO `r1`"},
				"SHOW GRANTS FOR `r2`": {"GRANT EVENT ON *.* TO `r2`", "GRANT `r1` TO `r2`", "GRANT `r2` TO `r2`"},
			},
			wantOK: true, covers: false,
			wantQ: []string{ownGrants, curRole, "SHOW GRANTS FOR `r1`", "SHOW GRANTS FOR `r2`"},
		},
		{
			name:  "MariaDB: a SET DEFAULT ROLE row holds no privilege",
			maria: true,
			rows: map[string][]string{
				ownGrants:              append(append([]string{}, own...), "SET DEFAULT ROLE `mr` FOR `u`@`%`"),
				curRole:                {"mr"},
				"SHOW GRANTS FOR `mr`": {"GRANT TRIGGER ON *.* TO `mr`"},
			},
			wantOK: true, covers: true,
		},
		{
			name: "MySQL 8: a SET DEFAULT ROLE row is skipped as well",
			rows: map[string][]string{
				ownGrants: append(append([]string{}, own...), "SET DEFAULT ROLE `mr` FOR `u`@`%`"),
				curRole:   {"`mr`@`%`"},
				ownGrants + " USING `mr`@`%`": {
					"GRANT TRIGGER ON *.* TO `u`@`%`",
					roleRow,
				},
			},
			wantOK: true, covers: true,
		},
		{
			name:  "MariaDB: a role row WITH ADMIN OPTION holds no privilege and is followed",
			maria: true,
			rows: map[string][]string{
				ownGrants:              {"GRANT USAGE ON *.* TO `u`@`%`", "GRANT `r1` TO `u`@`%` WITH ADMIN OPTION"},
				curRole:                {"r1"},
				"SHOW GRANTS FOR `r1`": {"GRANT USAGE ON *.* TO `r1`", "GRANT `r2` TO `r1` WITH ADMIN OPTION"},
				"SHOW GRANTS FOR `r2`": {"GRANT TRIGGER ON *.* TO `r2`"},
			},
			wantOK: true, covers: true,
		},
		{
			name: "CURRENT_ROLE is refused: skip with the role reason",
			rows: map[string][]string{ownGrants: own},
			errs: map[string]error{curRole: &mysql.MySQLError{Number: 1305}},
			// not in rows and not in errs would also be 1064
			wantOK: false, reason: "role",
			wantErr: true,
		},
		{
			name:   "USING is refused: skip with the role reason",
			rows:   map[string][]string{ownGrants: own, curRole: {"`mr`@`%`"}},
			wantOK: false, reason: "role", wantErr: true,
		},
		{
			name:   "a role name that cannot be read: skip with the role reason",
			rows:   map[string][]string{ownGrants: own, curRole: {"???"}},
			wantOK: false, reason: "role",
		},
		{
			name:   "a row of a form that is not known: skip with the form reason",
			rows:   map[string][]string{ownGrants: {"GRANT SELECT ON ???? TO `u`@`%`", roleRow}, curRole: {"NONE"}},
			wantOK: false, reason: "form",
		},
		{
			name:   "a role row that has no TO: skip with the form reason",
			rows:   map[string][]string{ownGrants: {"GRANT USAGE ON *.* TO `u`@`%`", "GRANT `mr`"}},
			wantOK: false, reason: "form",
		},
		{
			name:   "no role: as before",
			rows:   map[string][]string{ownGrants: {"GRANT TRIGGER ON *.* TO `u`@`%`"}},
			wantOK: true, covers: true,
		},
		{
			name:   "no role and a form that is not known",
			rows:   map[string][]string{ownGrants: {"SELECT 1"}},
			wantOK: false, reason: "form",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeServer{rows: c.rows, errs: c.errs}
			set, ok, reason, err := resolveGrants(context.Background(), f.query, c.maria)
			if c.wantErr && err == nil {
				t.Fatalf("no error, want the server's error")
			}
			if !c.wantErr && err != nil {
				t.Fatalf("error: %v", err)
			}
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v (reason %q)", ok, c.wantOK, reason)
			}
			if !ok {
				if !strings.Contains(reason, c.reason) {
					t.Errorf("reason %q does not mention %q", reason, c.reason)
				}
				return
			}
			if got := set.covers("probe", "TRIGGER"); got != c.covers {
				t.Errorf("covers TRIGGER = %v, want %v (%+v)", got, c.covers, set)
			}
			if c.wantQ != nil && strings.Join(f.asked, "|") != strings.Join(c.wantQ, "|") {
				t.Errorf("asked %q, want %q", f.asked, c.wantQ)
			}
		})
	}
}

// TestResolveGrantsRoleWarningsDiffer: the two reasons are told apart.
func TestResolveGrantsRoleWarningsDiffer(t *testing.T) {
	if roleReason == formReason {
		t.Fatal("the warning for a role is the same as for an unknown form")
	}
	if !strings.Contains(roleReason, "role") || strings.Contains(formReason, "role") {
		t.Errorf("reasons %q and %q do not tell role and form apart", roleReason, formReason)
	}
}

// TestResolveGrantsBrokenConnection: an error that is not the server's answer
// is returned as it is, and is not turned into a skip by the caller.
func TestResolveGrantsBrokenConnection(t *testing.T) {
	boom := errors.New("connection reset")
	f := &fakeServer{
		rows: map[string][]string{ownGrants: {"GRANT USAGE ON *.* TO `u`@`%`", "GRANT `mr`@`%` TO `u`@`%`"}},
		errs: map[string]error{curRole: boom},
	}
	_, ok, _, err := resolveGrants(context.Background(), f.query, false)
	if ok || !errors.Is(err, boom) {
		t.Errorf("ok = %v, err = %v; want false, the connection error", ok, err)
	}
}
