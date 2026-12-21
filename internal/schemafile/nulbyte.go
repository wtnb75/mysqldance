package schemafile

import (
	"fmt"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// escapeNULByte returns create with each NUL byte inside a string literal
// written as the two characters \0 (design document, section 11, B-264). The
// mysql client refuses a statement that holds a NUL byte, and the server reads
// \0 in a string as the same byte, so the restored object keeps its value. The
// result differs from SHOW CREATE for this object only.
//
// A NUL that is not in a string literal cannot be written that way and is an
// error: in a comment or a name, or where the dump cannot tell what the server
// that restores will read (the contents of /*M! ... */ and of a versioned
// /*!NNNNN ... */ are code to one server and a comment to another). So is any
// NUL under NO_BACKSLASH_ESCAPES, where \0 is two characters. A body without a
// NUL is returned unchanged. The error names the object and leaves the body out.
//
// The string literals are read under sqlMode, as the server does: a backslash
// escapes the next byte, a doubled quote continues the string, and with
// ANSI_QUOTES a "..." is a name.
func escapeNULByte(kind, name, create, sqlMode string) (string, error) {
	if strings.IndexByte(create, 0) < 0 {
		return create, nil
	}
	noBackslash, ansiQuotes := quoteModes(sqlMode)
	if noBackslash {
		return "", nulError(kind, name, "has a NUL byte, which cannot be written as \\0 under NO_BACKSLASH_ESCAPES")
	}
	out, ok := rewriteNUL(create, ansiQuotes)
	if !ok {
		return "", nulError(kind, name, "has a NUL byte outside a string (in a comment or a name, or where the server that restores may read it differently), or a string that does not end")
	}
	return out, nil
}

func nulError(kind, name, why string) error {
	return fmt.Errorf("%s %s %s", strings.ToLower(kind), sqlvalue.QuoteIdent(name), why)
}

// rewriteNUL returns s with each NUL in a string literal written as \0. It
// reports false if a NUL is anywhere else, or if a quote, comment or name does
// not end while a NUL has been seen.
func rewriteNUL(s string, ansiQuotes bool) (string, bool) {
	var b strings.Builder
	b.Grow(len(s) + 8)
	// skipTo copies s[i:j] as it is and refuses it if it holds a NUL.
	skipTo := func(i, j int) bool {
		b.WriteString(s[i:j])
		return strings.IndexByte(s[i:j], 0) < 0
	}
	ambiguous := false // inside /*M! ... */ or /*!NNNNN ... */
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0:
			return "", false
		case c == '\'' || c == '"' && !ansiQuotes:
			j, ok := rewriteString(&b, s, i)
			if !ok || ambiguous && strings.IndexByte(s[i:j], 0) >= 0 {
				return "", false
			}
			i = j
		case c == '`' || c == '"':
			j := closeQuote(s, i, false)
			if j < 0 || !skipTo(i, j+1) {
				return "", false
			}
			i = j + 1
		case c == '#' || strings.HasPrefix(s[i:], "--") && (i+2 == len(s) || s[i+2] <= ' '):
			j := len(s)
			if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 {
				j = i + nl
			}
			if !skipTo(i, j) {
				return "", false
			}
			i = j
		case strings.HasPrefix(s[i:], "/*!") || strings.HasPrefix(s[i:], "/*M!"):
			// Code to the server. Skip the mark and the version number.
			j := i + 3
			if s[i+2] == 'M' {
				j++
			}
			digits := j
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			b.WriteString(s[i:j])
			ambiguous = s[i+2] == 'M' || j-digits >= 5
			i = j
		case strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 || !skipTo(i, i+end+4) {
				return "", false
			}
			i += end + 4
		case ambiguous && strings.HasPrefix(s[i:], "*/"):
			ambiguous = false
			b.WriteString("*/")
			i += 2
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), true
}

// rewriteString copies the string literal that starts at s[i] to b, with each
// NUL (and the backslash before it) written as \0, and returns the index after
// the closing quote. It reports false if the string does not end.
func rewriteString(b *strings.Builder, s string, i int) (int, bool) {
	q := s[i]
	b.WriteByte(q)
	for j := i + 1; j < len(s); {
		switch c := s[j]; {
		case c == 0:
			b.WriteString(`\0`)
			j++
		case c == '\\' && j+1 < len(s) && s[j+1] == 0:
			b.WriteString(`\0`)
			j += 2
		case c == '\\' && j+1 < len(s):
			b.WriteString(s[j : j+2])
			j += 2
		case c == q && j+1 < len(s) && s[j+1] == q:
			b.WriteString(s[j : j+2])
			j += 2
		case c == q:
			b.WriteByte(q)
			return j + 1, true
		default:
			b.WriteByte(c)
			j++
		}
	}
	return 0, false
}
