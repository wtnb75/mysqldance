package schemafile

import (
	"fmt"
	"strings"

	"mysqldance/internal/sqlvalue"
)

// clientReading is one way a restoring client reads a statement. The clients
// disagree, and the dump cannot know which one will read the file.
//
// findsCommand follows the state machine of add_line in client/mysql.cc (MySQL
// 5.6, 5.7.44 and 8.4, MariaDB 11.4), including what looks odd in it; see the
// design document, section 11 (B-162). It reads bytes: a client whose character
// set has '\' as the second byte of a character (cp932, sjis, gbk) is not
// covered.
type clientReading struct {
	maria       bool // MariaDB's client rather than MySQL's
	noHint      bool // /*+ is an ordinary comment (MySQL's clients before 5.7)
	noBackslash bool // '\' is an ordinary byte in strings (NO_BACKSLASH_ESCAPES)
	ansiQuotes  bool // the same in "..." only, for MariaDB's client
	dollarQuote bool // $tag$ ... $tag$ is a quote (MySQL's 8.4 and 9 clients)
}

// hasClientCommand reports whether the client may read a backslash in body as
// one of its commands (\! runs a shell command), under the sql_mode body is
// restored with. It tries every reading and reports true if any of them finds a
// backslash outside quotes and comments, or has not closed a quote, a /* */
// comment or a hint when the body ends, as the client would then misread what
// follows. Strings are always read with escapes too, whatever sqlMode says.
func hasClientCommand(body, sqlMode string) bool {
	noBackslash, ansiQuotes := quoteModes(sqlMode)
	readings := []clientReading{
		{},
		{noHint: true},
		{dollarQuote: true},
		{maria: true, noHint: true},
	}
	// MariaDB's client knows of ANSI_QUOTES only from a MariaDB server.
	if ansiQuotes {
		readings = append(readings, clientReading{maria: true, noHint: true, ansiQuotes: true})
	}
	for _, r := range readings {
		if r.findsCommand(body) {
			return true
		}
		if r.noBackslash = noBackslash; noBackslash && r.findsCommand(body) {
			return true
		}
	}
	return false
}

// The kind of server-side comment the client thinks it is in. It forgets this at
// the end of each line, unlike a string or a /* */ comment.
const (
	noServerComment = iota
	versionComment  // /*! ... */
	hintComment     // /*+ ... */
)

func (r clientReading) findsCommand(body string) bool {
	var (
		quote     byte   // the open quote ('$' for a dollar quote), or 0
		dollarTag string // the tag that closes a dollar quote
		comment   bool   // inside a /* */ comment
		server    int
	)
	for line := range strings.SplitSeq(body, "\n") {
		server = noServerComment
	scan:
		for i := 0; i < len(line); i++ {
			c, rest := line[i], line[i:]
			literal := c == '\\' && quote != 0 && (quote == '`' || r.noBackslash || quote == '"' && r.ansiQuotes)
			switch {
			case !comment && c == '\\' && !literal:
				if quote == 0 {
					return true
				}
				i++ // the escaped byte
			case !comment && quote == 0 && server != hintComment &&
				(c == '#' || strings.HasPrefix(rest, "--") && (len(rest) == 2 || strings.IndexByte(" \t\v\f\r", rest[2]) >= 0)):
				break scan
			case quote == 0 && server != hintComment && strings.HasPrefix(rest, "/*") && !r.isServerComment(rest):
				comment = true
				i++
			case comment && server == noServerComment && strings.HasPrefix(rest, "*/"):
				comment = false
				i++
			default:
				// A mark of a server comment counts even inside a /* */ comment,
				// and then keeps the next */ from closing that comment.
				switch {
				case quote == 0 && strings.HasPrefix(rest, "/*"):
					if strings.HasPrefix(rest, "/*!") {
						server = versionComment
					} else if !r.noHint && strings.HasPrefix(rest, "/*+") {
						server = hintComment
					}
				case quote == 0 && server != noServerComment && strings.HasPrefix(rest, "*/"):
					server = noServerComment
				}
				switch {
				case quote != 0 && c == quote:
					if c != '$' {
						quote = 0
					} else if strings.HasPrefix(rest, dollarTag) {
						quote = 0
						i += len(dollarTag) - 1
					}
				case comment || quote != 0 || server == hintComment:
				case c == '\'' || c == '"' || c == '`':
					quote = c
				case c == '$' && r.dollarQuote:
					tag, unsure := dollarTagAt(line, i)
					if unsure {
						return true
					}
					if tag != "" {
						quote, dollarTag = '$', tag
						i += len(tag) - 1
					}
				}
			}
		}
	}
	// A hint left open on the last line hides the delimiter that follows it.
	return quote != 0 || comment || server == hintComment
}

// isServerComment reports whether the /* at the start of s opens a comment whose
// contents the client does not skip.
func (r clientReading) isServerComment(s string) bool {
	if strings.HasPrefix(s, "/*!") {
		return true
	}
	if r.maria && strings.HasPrefix(s, "/*M!") {
		return true
	}
	return !r.noHint && strings.HasPrefix(s, "/*+")
}

// dollarTagAt returns the $tag$ that opens a dollar quote at line[i], or "".
// Which non-ASCII bytes are part of a name depends, byte by byte, on the
// client's character set, so a $ next to one, or a tag that reaches one, is
// unsure.
func dollarTagAt(line string, i int) (tag string, unsure bool) {
	if i > 0 && line[i-1] >= 0x80 {
		return "", true
	}
	if i > 0 && isBareIdentByte(line[i-1]) {
		return "", false
	}
	j := i + 1
	for j < len(line) && line[j] != '$' && line[j] < 0x80 && isBareIdentByte(line[j]) {
		j++
	}
	if j == len(line) {
		return "", false
	}
	if line[j] != '$' {
		return "", line[j] >= 0x80
	}
	return line[i : j+1], false
}

// checkBody refuses a CREATE statement that the mysql client would not pass on
// to the server as it is. The body is left out of the error, as it may hold
// what should not be in a log.
func checkBody(kind, name, create, sqlMode string) error {
	var why string
	switch {
	case hasDelimiterLine(create):
		why = "has a line that starts with DELIMITER, which the mysql client would run as a command"
	case hasClientCommand(create, sqlMode):
		why = "has a backslash that the mysql client may run as a command (outside quotes and comments as one of the clients reads them), or ends inside a quote or comment"
	default:
		return nil
	}
	return fmt.Errorf("%s %s %s", kind, sqlvalue.QuoteIdent(name), why)
}
