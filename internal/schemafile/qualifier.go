package schemafile

import "strings"

// MentionsDB reports whether stmt, the SHOW CREATE text of a trigger, routine or
// event created under sqlMode, holds a name qualified with the database db
// (`db`.x, db.x, `db`.`x`) outside strings and comments. Such a body keeps
// pointing at db when the dump is restored under another database name (B-154).
// With foldCase the names are compared without regard to case
// (lower_case_table_names is not 0).
//
// It is a scan for tokens, not a parse, so it can be wrong in both directions: a
// variable or a label named like the database, followed by a dot, counts (so does
// NEW.x in a trigger of a database named new), and a name built inside a prepared
// statement's string does not. The caller only warns, and never changes the
// statement. A /*! ... */ comment is read as code, since the server runs it. A
// string or quoted name that does not end stops the scan.
//
// sqlMode changes how the text is cut into tokens: with NO_BACKSLASH_ESCAPES a
// backslash in a string is an ordinary character, and with ANSI_QUOTES a
// double-quoted token is a name, not a string.
func MentionsDB(stmt, db, sqlMode string, foldCase bool) bool {
	noBackslash, ansiQuotes := quoteModes(sqlMode)
	same := func(name string) bool {
		if foldCase {
			return strings.EqualFold(name, db)
		}
		return name == db
	}
	var prev byte // the last byte of the previous token, 0 at the start
	for i := 0; i < len(stmt); {
		if j := skipFiller(stmt, i); j != i {
			i = j
			continue
		}
		c := stmt[i]
		switch {
		case c == '/' && i+1 < len(stmt) && stmt[i+1] == '*':
			// Executable comment: skip the marker and the version number, then
			// read the rest as code (the closing */ is punctuation).
			i += 2
			if strings.HasPrefix(stmt[i:], "M!") {
				i++
			}
			i++ // the "!"
			for i < len(stmt) && stmt[i] >= '0' && stmt[i] <= '9' {
				i++
			}
		case c == '\'' || c == '"' && !ansiQuotes:
			end := closeQuote(stmt, i, !noBackslash)
			if end < 0 {
				return false
			}
			i, prev = end+1, c
		case c == '`' || c == '"' || isBareIdentByte(c):
			start := i
			if c == '`' || c == '"' {
				// A name has no backslash escape, whatever the mode.
				end := closeQuote(stmt, i, false)
				if end < 0 {
					return false
				}
				i = end + 1
			} else {
				for i < len(stmt) && isBareIdentByte(stmt[i]) {
					i++
				}
			}
			last := stmt[i-1]
			if prev != '.' && prev != '@' && same(unquoteIdent(stmt[start:i])) && qualifies(stmt, i, ansiQuotes) {
				return true
			}
			prev = last
		default:
			i, prev = i+1, c
		}
	}
	return false
}

// quoteModes reports whether sqlMode has the modes that change how quotes are
// read.
func quoteModes(sqlMode string) (noBackslash, ansiQuotes bool) {
	for m := range strings.SplitSeq(sqlMode, ",") {
		switch strings.ToUpper(strings.TrimSpace(m)) {
		case "NO_BACKSLASH_ESCAPES":
			noBackslash = true
		case "ANSI_QUOTES":
			ansiQuotes = true
		}
	}
	return noBackslash, ansiQuotes
}

// skipFiller returns the index after the blanks and comments that start at
// s[i], or i if none does. A /*! or /*M! comment is code and is not skipped. A
// comment that does not end runs to the end of s.
func skipFiller(s string, i int) int {
	for i < len(s) {
		switch c := s[i]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '#' || (c == '-' && strings.HasPrefix(s[i:], "--") && (i+2 == len(s) || s[i+2] <= ' ')):
			nl := strings.IndexByte(s[i:], '\n')
			if nl < 0 {
				return len(s)
			}
			i += nl + 1
		case strings.HasPrefix(s[i:], "/*") && !strings.HasPrefix(s[i:], "/*!") && !strings.HasPrefix(s[i:], "/*M!"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return len(s)
			}
			i += end + 4
		default:
			return i
		}
	}
	return i
}

// closeQuote returns the index of the quote closing the quoted token that starts
// at s[i], or -1 if it does not end. A doubled quote continues the token; with
// backslash, a backslash in a string escapes the next byte (see skipQuoted).
func closeQuote(s string, i int, backslash bool) int {
	if backslash {
		return skipQuoted(s, i)
	}
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		if s[j] != q {
			continue
		}
		if j+1 < len(s) && s[j+1] == q {
			j++
			continue
		}
		return j
	}
	return -1
}

// qualifies reports whether a dot follows at s[i:] (blanks and comments
// allowed) and then the start of a name.
func qualifies(s string, i int, ansiQuotes bool) bool {
	i = skipFiller(s, i)
	if i >= len(s) || s[i] != '.' {
		return false
	}
	i = skipFiller(s, i+1)
	if i >= len(s) {
		return false
	}
	c := s[i]
	return c == '`' || (c == '"' && ansiQuotes) || isBareIdentByte(c)
}
