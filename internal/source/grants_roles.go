package source

import (
	"context"
	"fmt"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// The reasons the privilege check is skipped, as the warning says them. They
// differ so that the warning tells which of the two the operator faces.
const (
	// formReason: a row of SHOW GRANTS is not of a known form.
	formReason = "SHOW GRANTS has a form this does not understand"
	// roleReason: the account has a role, and the privileges of the roles in
	// effect could not be read.
	roleReason = "the account has a role, and the privileges of its active roles could not be read, so the privilege check is skipped"
)

// lineReader runs a statement and returns the first column of every row.
type lineReader func(ctx context.Context, query string) ([]string, error)

// resolveGrants reads the privileges the account holds now, roles in effect
// included. The server lists only what these privileges let the account see,
// so a role that is not in effect counts for nothing.
//
// A `GRANT role TO account` row is not a privilege. When there is one, the roles
// in effect are read (SELECT CURRENT_ROLE()) and their privileges are added to
// the account's own: on MySQL 8 by SHOW GRANTS ... USING, on MariaDB, which does
// not fold them in, by SHOW GRANTS FOR each role and the roles it holds in turn.
//
// ok is false, with the reason, when the privileges cannot be told; the caller
// then skips the check. err is a failed statement; reason is then set too, and
// the caller decides from the kind of error whether it is a skip or a failure.
func resolveGrants(ctx context.Context, q lineReader, maria bool) (set grantSet, ok bool, reason string, err error) {
	lines, err := q(ctx, "SHOW GRANTS FOR CURRENT_USER()")
	if err != nil {
		return nil, false, "SHOW GRANTS failed", err
	}
	own, roleRows, known := splitRoleRows(lines)
	if !known {
		return nil, false, formReason, nil
	}
	all := own
	if len(roleRows) > 0 {
		extra, why, err := activeRoleGrants(ctx, q, maria)
		if err != nil {
			return nil, false, roleReason, err
		}
		if why != "" {
			return nil, false, why, nil
		}
		all = append(all, extra...)
	}
	set, ok = parseGrants(all)
	if !ok {
		return nil, false, formReason, nil
	}
	return set, true, "", nil
}

// splitRoleRows separates the `GRANT role TO account` rows (no ON) from the
// others, and drops the `SET DEFAULT ROLE` rows of MariaDB. known is false when a
// role row has no TO.
func splitRoleRows(lines []string) (others, roleRows []string, known bool) {
	for _, line := range lines {
		// MariaDB prints the default role of the account as a row of its own; it
		// holds no privilege.
		if strings.HasPrefix(line, "SET DEFAULT ROLE ") {
			continue
		}
		rest, found := strings.CutPrefix(line, "GRANT ")
		if found && indexOutsideQuotes(rest, " ON ") < 0 {
			if indexOutsideQuotes(rest, " TO ") < 0 {
				return nil, nil, false
			}
			roleRows = append(roleRows, line)
			continue
		}
		others = append(others, line)
	}
	return others, roleRows, true
}

// activeRoleGrants returns the grant rows (no role rows) of the roles in effect.
// why is set, and rows is empty, when the roles cannot be understood.
func activeRoleGrants(ctx context.Context, q lineReader, maria bool) (rows []string, why string, err error) {
	cur, err := q(ctx, "SELECT CURRENT_ROLE()")
	if err != nil {
		return nil, "", fmt.Errorf("SELECT CURRENT_ROLE(): %w", err)
	}
	if len(cur) != 1 {
		return nil, roleReason, nil
	}
	value := strings.TrimSpace(cur[0])
	if value == "" || strings.EqualFold(value, "NONE") {
		return nil, "", nil
	}
	if maria {
		return mariadbRoleGrants(ctx, q, value)
	}
	roles, ok := parseAccountList(value)
	if !ok {
		return nil, roleReason, nil
	}
	stmt := "SHOW GRANTS FOR CURRENT_USER() USING " + strings.Join(roles, ", ")
	got, err := q(ctx, stmt)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", stmt, err)
	}
	others, _, known := splitRoleRows(got)
	if !known {
		return nil, formReason, nil
	}
	return others, "", nil
}

// mariadbRoleGrants reads SHOW GRANTS FOR the role and, in turn, for every role
// it holds. A role is read once, so a loop of roles ends.
func mariadbRoleGrants(ctx context.Context, q lineReader, first string) (rows []string, why string, err error) {
	seen := map[string]bool{first: true}
	queue := []string{first}
	for len(queue) > 0 {
		role := queue[0]
		queue = queue[1:]
		stmt := "SHOW GRANTS FOR " + sqlvalue.QuoteIdent(role)
		got, err := q(ctx, stmt)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", stmt, err)
		}
		others, roleRows, known := splitRoleRows(got)
		if !known {
			return nil, formReason, nil
		}
		rows = append(rows, others...)
		for _, row := range roleRows {
			names, ok := grantedRoleNames(row)
			if !ok {
				return nil, formReason, nil
			}
			for _, n := range names {
				if !seen[n] {
					seen[n] = true
					queue = append(queue, n)
				}
			}
		}
	}
	return rows, "", nil
}

// grantedRoleNames returns the role names of a `GRANT r1, r2 TO ...` row.
func grantedRoleNames(row string) ([]string, bool) {
	rest := strings.TrimPrefix(row, "GRANT ")
	toAt := indexOutsideQuotes(rest, " TO ")
	if toAt < 0 {
		return nil, false
	}
	var names []string
	for _, part := range splitOutsideBackticks(rest[:toAt]) {
		name, tail, ok := readIdent(strings.TrimSpace(part))
		if !ok || tail != "" {
			return nil, false
		}
		names = append(names, name)
	}
	return names, len(names) > 0
}

// parseAccountList reads `name`@`host`, `name`@`host`: what CURRENT_ROLE() gives
// on MySQL 8. It returns the accounts quoted again, to be put in a statement.
func parseAccountList(s string) ([]string, bool) {
	var out []string
	for _, part := range splitOutsideBackticks(s) {
		part = strings.TrimSpace(part)
		if !strings.HasPrefix(part, "`") {
			return nil, false
		}
		name, rest, ok := readIdent(part)
		if !ok || !strings.HasPrefix(rest, "@") || !strings.HasPrefix(rest[1:], "`") {
			return nil, false
		}
		host, rest, ok := readIdent(rest[1:])
		if !ok || rest != "" {
			return nil, false
		}
		out = append(out, sqlvalue.QuoteIdent(name)+"@"+sqlvalue.QuoteIdent(host))
	}
	return out, len(out) > 0
}

// splitOutsideBackticks splits s at the commas that are not in a `quoted` part.
func splitOutsideBackticks(s string) []string {
	var parts []string
	inQuote, start := false, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '`':
			inQuote = !inQuote
		case s[i] == ',' && !inQuote:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}
