package source

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"

	"mysqldance/internal/finding"
)

// lockNeed is what decides whether the dump that check asks about takes the
// global read lock.
type lockNeed struct {
	jobs   int // the --jobs of the dump; 0 means 1
	noLock bool
	// nonInnoDB describes the first table that is not InnoDB, empty if there is
	// none.
	nonInnoDB string
}

// serverLockFinding is C03 for the dump of dbs that cfg describes. The dump
// decides the lock over all of them, so there is one result for the server.
func (s *Snapshot) serverLockFinding(ctx context.Context, cfg Config, dbs []string) (finding.Finding, error) {
	need := lockNeed{jobs: cfg.Jobs, noLock: cfg.NoLock}
	if !cfg.NoLock {
		var err error
		if need.nonInnoDB, err = s.firstNonInnoDB(ctx, dbs); err != nil {
			return finding.Finding{}, err
		}
	}
	return lockPrivilegeFinding(ctx, s.queryLines, s.dialect.name == mariadb.name, need)
}

// lockPrivilegeFinding is the check C03 (design document, section 13.4):
// whether the account may take the lock that the dump needs. It reads the grants
// only when a lock is needed, and never takes the lock to find out. An error is
// a failure that is not the server's answer to SHOW GRANTS.
func lockPrivilegeFinding(ctx context.Context, q lineReader, maria bool, need lockNeed) (finding.Finding, error) {
	f := finding.Finding{ID: "C03", Scope: finding.Server, Severity: finding.OK}
	parallel := need.jobs > 1
	nonInnoDB := !need.noLock && need.nonInnoDB != ""
	if !parallel && !nonInnoDB {
		if need.noLock {
			f.Message = "a dump with --no-lock takes no global read lock, so it needs no RELOAD privilege"
		} else {
			f.Message = "a dump needs no global read lock: every table is InnoDB and --jobs is 1"
		}
		return f, nil
	}

	var why []string
	if parallel {
		why = append(why, fmt.Sprintf("--jobs %d", need.jobs))
	}
	if nonInnoDB {
		why = append(why, need.nonInnoDB+" is not InnoDB")
	}
	reason := "a dump takes a global read lock (" + strings.Join(why, "; ") + ")"

	// The rows of SHOW GRANTS can hold a password hash: none of them is printed.
	set, known, _, err := resolveGrants(ctx, q, maria)
	if err != nil {
		if _, isServer := errors.AsType[*mysql.MySQLError](err); !isServer {
			return finding.Finding{}, err
		}
		known = false
	}
	switch {
	case !known:
		f.Severity = finding.Unknown
		f.Message = reason + ", but could not tell from SHOW GRANTS whether the account holds the RELOAD privilege; " +
			"check does not take the lock to find out"
	case set.coversGlobal("RELOAD", "FLUSH_TABLES"):
		f.Message = reason + ", and the account holds the privilege for it"
	default:
		f.Severity = finding.Error
		f.Message = fmt.Sprintf("%s, which needs the RELOAD privilege on *.* (%s), and the account does not hold it", reason, lockPrivilegeNote)
		f.Recommend = []string{"grant RELOAD on *.*"}
		switch {
		case parallel && nonInnoDB:
			// --jobs 1 alone still needs the lock, and --no-lock needs --jobs 1.
			f.Recommend = append(f.Recommend, "--jobs 1 --no-lock")
		case parallel:
			f.Recommend = append(f.Recommend, "--jobs 1")
		default:
			f.Recommend = append(f.Recommend, "--no-lock")
		}
		if nonInnoDB {
			f.Message += "; with --no-lock the data of the tables that are not InnoDB is not covered by the consistent snapshot"
		}
	}
	return f, nil
}
