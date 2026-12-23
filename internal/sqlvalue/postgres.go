package sqlvalue

import (
	"bytes"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
)

// PGKind says how a PostgreSQL column takes its values.
type PGKind int

const (
	// PGNumber is any integer or numeric column: the digits the server
	// returned are valid as they are.
	PGNumber PGKind = iota
	// PGFloat is a real or double precision column. Its digits are valid as
	// they are, except that -0 is written as the string '-0' (B-092).
	PGFloat
	// PGBool is a boolean column made from TINYINT(1).
	PGBool
	// PGBit is a bit(n) column; PGColumn.Bits is n.
	PGBit
	// PGText is a character or JSON column (text, varchar, json).
	PGText
	// PGBytea is a binary or spatial column.
	PGBytea
	// PGDate is a date column.
	PGDate
	// PGTimestamp is a timestamp or timestamptz column (from DATETIME or
	// TIMESTAMP). The session time zone is UTC, as in the dump.
	PGTimestamp
	// PGTime is an interval column (from TIME, whose range is wider than the
	// time of day).
	PGTime
)

// PGColumn describes the PostgreSQL column a value goes into.
type PGColumn struct {
	Kind PGKind
	// Bits is the width of a PGBit column.
	Bits int
}

// QuotePGIdent quotes a PostgreSQL identifier, doubling embedded double quotes.
func QuotePGIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// ValueError is the error of a value PostgreSQL cannot hold. Error names the
// value, Reason does not, for output that must not hold data.
type ValueError struct {
	Reason string
	// ZeroDate is set for a date with a year of 0, or a month or a day of 0.
	ZeroDate bool
	msg      string
}

func (e *ValueError) Error() string { return e.msg }

func valueError(reason, format string, a ...any) *ValueError {
	return &ValueError{Reason: reason, msg: fmt.Sprintf(format, a...)}
}

// isZeroDate tells whether raw, a date or a datetime as the server writes it,
// has a year of 0 or a month or a day of 0.
func isZeroDate(raw []byte) bool {
	return len(raw) >= 10 && (string(raw[:4]) == "0000" || string(raw[5:7]) == "00" || string(raw[8:10]) == "00")
}

// PostgresLiteral formats raw (as returned by the MySQL text protocol) as a
// PostgreSQL literal for column c. The session must have
// standard_conforming_strings on, so that a backslash in '...' is literal.
//
// A value PostgreSQL cannot hold (a NUL byte in text, a zero, partial or year-0 date,
// a TINYINT(1) other than 0 and 1) is an error: the dump must not change it or
// leave it out.
//
// A text value holding a line break is written as an E'...' string with \n and
// \r escapes, which keeps one record on one line.
func PostgresLiteral(c PGColumn, raw []byte, isNull bool) (string, error) {
	if isNull {
		return "NULL", nil
	}
	switch c.Kind {
	case PGNumber:
		return string(raw), nil
	case PGFloat:
		// A bare -0 is the integer 0 negated and a numeric -0e0 has no sign;
		// a quoted '-0' is read by float4in / float8in, which keep it.
		if isNegativeZero(raw) {
			return "'-0'", nil
		}
		return string(raw), nil
	case PGBool:
		switch string(raw) {
		case "0":
			return "false", nil
		case "1":
			return "true", nil
		}
		return "", valueError("a TINYINT(1) value is not 0 or 1, which PostgreSQL boolean cannot hold",
			"value %q of a TINYINT(1) column is not 0 or 1, which PostgreSQL boolean cannot hold", raw)
	case PGBit:
		n := new(big.Int).SetBytes(raw)
		if c.Bits <= 0 || n.BitLen() > c.Bits {
			return "", valueError(fmt.Sprintf("a value does not fit BIT(%d)", c.Bits), "value 0x%X does not fit BIT(%d)", raw, c.Bits)
		}
		digits := n.Text(2)
		return "B'" + strings.Repeat("0", c.Bits-len(digits)) + digits + "'", nil
	case PGBytea:
		return `'\x` + hexBody(raw) + "'", nil
	case PGDate:
		if d, err := time.Parse("2006-01-02", string(raw)); err != nil || d.Year() < 1 {
			e := valueError("not a date PostgreSQL accepts", "%q is not a date PostgreSQL accepts", raw)
			e.ZeroDate = isZeroDate(raw)
			return "", e
		}
		return "'" + string(raw) + "'", nil
	case PGTimestamp:
		if d, err := time.Parse("2006-01-02 15:04:05.999999", string(raw)); err != nil || d.Year() < 1 {
			e := valueError("not a date and time PostgreSQL accepts", "%q is not a date and time PostgreSQL accepts", raw)
			e.ZeroDate = isZeroDate(raw)
			return "", e
		}
		return "'" + string(raw) + "'", nil
	case PGTime:
		if !mysqlTime.Match(raw) {
			return "", valueError("not a time of the form [-]H:MM:SS[.ffffff]", "%q is not a time of the form [-]H:MM:SS[.ffffff]", raw)
		}
		return "'" + string(raw) + "'", nil
	}
	return pgText(raw)
}

var mysqlTime = regexp.MustCompile(`^-?\d{1,3}:[0-5]\d:[0-5]\d(\.\d{1,6})?$`)

func pgText(raw []byte) (string, error) {
	if bytes.IndexByte(raw, 0) >= 0 {
		const reason = "a text value holds a NUL byte, which PostgreSQL cannot store"
		return "", valueError(reason, reason)
	}
	s := strings.ReplaceAll(string(raw), "'", "''")
	if !strings.ContainsAny(s, "\n\r") {
		return "'" + s + "'", nil
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, "\r", `\r`)
	return "E'" + s + "'", nil
}
