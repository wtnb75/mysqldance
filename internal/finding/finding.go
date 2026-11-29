// Package finding defines the result of one check, shared by the dump (which
// stops at the first error) and mysqldance check (which lists them all). It
// depends on no other package of this module, so both can import it.
package finding

import "errors"

// Severity is how serious a Finding is.
type Severity string

// The severities, as they are printed.
const (
	Error   Severity = "error"
	Warn    Severity = "warn"
	Info    Severity = "info"
	OK      Severity = "ok"
	Unknown Severity = "unknown"
)

// Scope is what kind of object a Finding is about.
type Scope string

// The scopes, as they are printed.
const (
	Server   Scope = "server"
	Database Scope = "database"
	Table    Scope = "table"
	Column   Scope = "column"
)

// Finding is the result of one check on one object.
type Finding struct {
	ID        string // the check, such as "C05"
	Severity  Severity
	Scope     Scope
	Object    string // the name of the database, table or column; empty for the server
	Message   string
	Recommend []string
}

// FirstError returns an error with the Message of the first Finding whose
// Severity is Error, or nil if there is none. The dump uses it to stop with the
// same message the check shows.
func FirstError(fs []Finding) error {
	for _, f := range fs {
		if f.Severity == Error {
			return errors.New(f.Message)
		}
	}
	return nil
}
