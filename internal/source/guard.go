package source

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// checkReadOnlyStatement fails unless q is one of the statements that
// mysqldance check may send (design document, section 13.6): SELECT, SHOW, SET
// of a session variable, START TRANSACTION READ ONLY and ROLLBACK. The kind of
// a statement is told by its first words, and it is a guard against a statement
// that check was never meant to send, not a SQL parser: no statement of check
// holds a semicolon or a comment, so any of them is refused, and so are the
// forms of SELECT and SET that change the server or take a lock. In a SELECT or
// SHOW, the functions that take a lock are refused, and so is a
// backtick-quoted name followed by "(", which calls a function of any name.
// What is inside a backtick-quoted identifier is not looked at, since the names
// of the server may hold anything (see emptyIdentifiers); string literals are.
func checkReadOnlyStatement(q string) error {
	s := strings.TrimSpace(q)
	words := strings.Fields(strings.ToUpper(s))
	if len(words) > 0 && (words[0] == "SELECT" || words[0] == "SHOW") {
		var readable bool
		if s, readable = emptyIdentifiers(s); !readable {
			return fmt.Errorf("check is read-only: refusing the statement %q", q)
		}
		words = strings.Fields(strings.ToUpper(s))
	}
	if s == "" || strings.ContainsAny(s, ";#") || strings.Contains(s, "/*") || strings.Contains(s, "--") {
		return fmt.Errorf("check is read-only: refusing the statement %q", q)
	}
	joined := " " + strings.Join(words, " ") + " "
	ok := false
	switch words[0] {
	case "ROLLBACK":
		ok = true
	case "SHOW":
		ok = !callsRefusedFunction(joined)
	case "SELECT":
		ok = !lockingSelect.MatchString(joined) && !callsRefusedFunction(joined)
	case "SET":
		// Only the three forms that pinSession sends, each on the session:
		// SET GLOBAL, SET PERSIST, SET PASSWORD, SET ROLE and the like change
		// the server or the account. GLOBAL and PERSIST are looked for in the
		// whole statement, so a list (SET SESSION a = 1, GLOBAL b = 2) is refused.
		ok = len(words) > 1 && slices.Contains([]string{"SESSION", "NAMES", "TIME_ZONE"}, words[1]) &&
			!globalSet.MatchString(joined)
	case "START":
		ok = joined == " START TRANSACTION READ ONLY "
	}
	if !ok {
		return fmt.Errorf("check is read-only: refusing the statement %q", q)
	}
	return nil
}

// emptyIdentifiers returns q with each backtick-quoted identifier emptied to a
// pair of backticks, which is no word and keeps its neighbors apart. It is false
// when a quote is not closed, or when a string literal holds a backslash (where
// such a string ends depends on sql_mode) or a backtick (no statement of check
// has one there). Strings are otherwise kept as they are.
func emptyIdentifiers(q string) (string, bool) {
	var b strings.Builder
	var quote byte // 0 outside quotes
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch quote {
		case 0:
			if c == '`' || c == '\'' || c == '"' {
				quote = c
			}
		case '`':
			if c != '`' {
				continue
			}
			if i+1 < len(q) && q[i+1] == '`' {
				i++
				continue
			}
			quote = 0
		default:
			if c == '`' || c == '\\' {
				return "", false
			}
			if c == quote {
				quote = 0
			}
		}
		b.WriteByte(c)
	}
	return b.String(), quote == 0
}

// callsRefusedFunction reports whether a SELECT or SHOW, upper-cased, with its
// identifiers emptied and its words joined by single spaces, calls a function
// that check never calls.
func callsRefusedFunction(joined string) bool {
	return lockingFunction.MatchString(joined) || quotedCall.MatchString(joined)
}

// lockingSelect matches the parts of a SELECT that write a file on the server or
// take a lock by their syntax, in the upper-cased statement without the names
// in its identifiers. It is a filter for the statements check never sends, not a
// proof that any other SELECT is harmless: the server's READ ONLY transaction,
// where there is one (see startReadOnly), is the other barrier against a write.
var lockingSelect = regexp.MustCompile(`\bINTO\s+(OUTFILE|DUMPFILE)\b|\bFOR\s+(UPDATE|SHARE)\b|\bLOCK\s+IN\s+SHARE\s+MODE\b`)

// lockingFunction matches a call of a function that takes a lock or keeps the
// server waiting. A READ ONLY transaction does not stop these.
var lockingFunction = regexp.MustCompile(`\b(GET_LOCK|RELEASE_LOCK|RELEASE_ALL_LOCKS|IS_FREE_LOCK|IS_USED_LOCK|SLEEP)\s*\(`)

// quotedCall matches an emptied identifier followed by "(": MySQL calls a
// function by a quoted name too, and the name is not there to be told apart.
var quotedCall = regexp.MustCompile("``" + `\s*\(`)

// globalSet matches GLOBAL, PERSIST and PERSIST_ONLY as words (also as in
// @@GLOBAL.x), so SET statements that change the server are refused wherever
// they stand in the statement.
var globalSet = regexp.MustCompile(`\b(GLOBAL|PERSIST|PERSIST_ONLY)\b`)

var errGuardTx = errors.New("check is read-only: transactions are started with START TRANSACTION READ ONLY only")

// guardConnector wraps a driver.Connector so that every statement of its
// connections is checked by checkReadOnlyStatement before it is sent. A refused
// statement never reaches the server. seen, when set, gets every statement that
// was let through, which is how the tests see what check sent.
type guardConnector struct {
	inner driver.Connector
	seen  func(query string)
}

func (g guardConnector) Connect(ctx context.Context) (driver.Conn, error) {
	c, err := g.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &guardConn{Conn: c, seen: g.seen}, nil
}

func (g guardConnector) Driver() driver.Driver { return g.inner.Driver() }

// guardConn is a driver.Conn that checks the statements. It forwards the
// optional interfaces of the connection it wraps, so that database/sql does not
// fall back to preparing statements (which this guard would also check).
type guardConn struct {
	driver.Conn
	seen func(query string)
}

func (c *guardConn) allow(q string) error {
	if err := checkReadOnlyStatement(q); err != nil {
		return err
	}
	if c.seen != nil {
		c.seen(q)
	}
	return nil
}

func (c *guardConn) Prepare(q string) (driver.Stmt, error) {
	if err := c.allow(q); err != nil {
		return nil, err
	}
	return c.Conn.Prepare(q)
}

func (c *guardConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	if err := c.allow(q); err != nil {
		return nil, err
	}
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return p.PrepareContext(ctx, q)
	}
	return c.Conn.Prepare(q)
}

func (c *guardConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.allow(q); err != nil {
		return nil, err
	}
	e, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return e.ExecContext(ctx, q, args)
}

func (c *guardConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.allow(q); err != nil {
		return nil, err
	}
	qr, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return qr.QueryContext(ctx, q, args)
}

// Begin and BeginTx would send START TRANSACTION, which is not read-only.
func (c *guardConn) Begin() (driver.Tx, error) { return nil, errGuardTx }

func (c *guardConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return nil, errGuardTx
}

func (c *guardConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *guardConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *guardConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *guardConn) CheckNamedValue(nv *driver.NamedValue) error {
	if n, ok := c.Conn.(driver.NamedValueChecker); ok {
		return n.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}
