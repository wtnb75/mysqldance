package writer

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// unmappableGuard is what the writers of the targets without a character-set
// literal (SQLite, PostgreSQL) do with a value that kept its original bytes
// (B-233, B-235): by default it is an error naming the table, the column and the
// row key; with replace it is written as the "?" the server returned, and the
// guard counts them per column for a warning. It never holds a value.
type unmappableGuard struct {
	target  string // "sqlite" or "postgres", for the message
	db      string
	table   string
	columns []sqlvalue.Column
	keyIdx  []int
	replace bool

	rows     int64
	counts   []int
	charsets []string
}

func newUnmappableGuard(target, db string, t source.TableInfo, replace bool) *unmappableGuard {
	return &unmappableGuard{
		target: target, db: db, table: t.Name, columns: t.Columns, keyIdx: keyColumns(t), replace: replace,
		counts: make([]int, len(t.Columns)), charsets: make([]string, len(t.Columns)),
	}
}

// unmapped reports whether "?" stands for bytes of v that its character set has
// no character for, whether or not they could be read (B-278), and returns that
// character set.
func unmapped(v sqlvalue.Value) (charset string, ok bool) {
	if cs, lost := v.LostOriginal(); lost {
		return cs, true
	}
	// An empty original is the same as no original: nothing was lost.
	orig, cs, ok := v.Original()
	return cs, ok && len(orig) > 0
}

// check looks at one row, before it is rendered.
func (g *unmappableGuard) check(row []sqlvalue.Value) error {
	g.rows++
	for i, v := range row {
		cs, ok := unmapped(v)
		if !ok {
			continue
		}
		// The reader makes a value for each column, so this is a bug elsewhere; it is
		// refused rather than written as "?" without a word.
		if i >= len(g.columns) {
			return fmt.Errorf("table %q: a row has more values than columns (%d), and value %d has bytes that character set %s has no character for",
				g.db+"."+g.table, len(g.columns), i+1, cs)
		}
		if !g.replace {
			// --target mysql stops on a value whose bytes could not be read too (B-278).
			hint := ""
			if _, lost := v.LostOriginal(); lost {
				hint = " (--target mysql also needs a larger max_allowed_packet on the server for this value)"
			}
			return fmt.Errorf("table %q, column %q, %s: the value has bytes that character set %s has no character for "+
				"(the server returns \"?\"); --target %s cannot keep them. "+
				"Use --target mysql, fix the data, or pass --replace-unmappable to write \"?\" instead%s",
				g.db+"."+g.table, g.columns[i].Name, g.rowName(row), cs, g.target, hint)
		}
		// Counted before the row is rendered: a row that fails later stops the table, and
		// only a table that finished has its warnings logged.
		g.counts[i]++
		g.charsets[i] = cs
	}
	return nil
}

// rowName says which row it is: the values of the ordering key, else the number
// of the row in the table. The bytes of the value that was lost are not part of it.
// The key values are shown on purpose (B-235): the error is how the user finds the row.
func (g *unmappableGuard) rowName(row []sqlvalue.Value) string {
	if len(g.keyIdx) == 0 {
		return fmt.Sprintf("row %d in the order of the output (the table has no usable key)", g.rows)
	}
	parts := make([]string, len(g.keyIdx))
	for n, at := range g.keyIdx {
		// A key value that was lost reads "?", the same as a real "?" and as every
		// other lost value; its bytes are not shown (B-235), so it is named as such.
		if _, ok := unmapped(row[at]); ok {
			parts[n] = g.columns[at].Name + "=<unmappable>"
			continue
		}
		parts[n] = g.columns[at].Name + "=" + keyText(row[at].Bytes())
	}
	return "row key (" + strings.Join(parts, ", ") + ")"
}

// maxKeyBytes caps how much of one key value an error shows.
const maxKeyBytes = 64

// keyText shows a key value, cut to maxKeyBytes: text as it is, quoted when it
// has a character that could be read as the end of the part (", " or ")"), and
// anything else as hex.
func keyText(b []byte) string {
	more := ""
	if len(b) > maxKeyBytes {
		// Cut at the start of a character, so a UTF-8 key stays text.
		cut := maxKeyBytes
		for cut > 0 && !utf8.RuneStart(b[cut]) {
			cut--
		}
		b, more = b[:cut], "..."
	}
	if utf8.Valid(b) && !strings.ContainsFunc(string(b), func(r rune) bool { return !unicode.IsPrint(r) }) {
		if strings.ContainsAny(string(b), ", )\"\\=") || len(b) == 0 {
			return strconv.Quote(string(b)) + more
		}
		return string(b) + more
	}
	return fmt.Sprintf("0x%X", b) + more
}

// warnings returns one warning per column that had a value replaced, in column
// order. It names the column and the count, never a value.
func (g *unmappableGuard) warnings() []Warning {
	var out []Warning
	for i, n := range g.counts {
		if n == 0 {
			continue
		}
		out = append(out, Warning{Table: g.table, Message: fmt.Sprintf(
			"column %s has %d %s with bytes that character set %s has no character for; they are written as \"?\" (--replace-unmappable)",
			sqlvalue.QuoteIdent(g.columns[i].Name), n, valueNoun(n), g.charsets[i])})
	}
	return out
}

// valueNoun is "value" for one and "values" for any other count, for the
// warnings that count the values of a column.
func valueNoun(n int) string {
	if n == 1 {
		return "value"
	}
	return "values"
}
