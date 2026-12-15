package dumpread

import (
	"errors"
	"fmt"
)

// The errors of the row parser say what is wrong and where (a byte offset in the
// line), never what the bytes are: a dump can hold the very values a scan looks for.
var (
	errRowStart    = errors.New("a row does not start with \"(\"")
	errRowEnd      = errors.New("a row does not end with \"),\" or \");\"")
	errUnterminate = errors.New("a string literal is not terminated")
	errBadHex      = errors.New("a hex literal is not an even number of hex digits")
	errBadBit      = errors.New("a bit literal holds something other than 0 and 1")
	errBadValue    = errors.New("a value is not a literal this reader knows")
)

// parseRow reads one row line, "(v1,v2,...)" followed by "," or ";", and returns
// its values (a nil value is NULL; an empty string is a non-nil empty slice) and
// that last byte. dst is reused for the slice of values. The values are copies:
// they stay valid after line is reused.
func parseRow(line []byte, dst [][]byte) (vals [][]byte, end byte, err error) {
	vals = dst[:0]
	if len(line) == 0 || line[0] != '(' {
		return nil, 0, errRowStart
	}
	i := 1
	for {
		i = skipSpace(line, i)
		v, next, err := parseValue(line, i)
		if err != nil {
			return nil, 0, fmt.Errorf("at byte %d: %w", i, err)
		}
		vals = append(vals, v)
		i = skipSpace(line, next)
		if i >= len(line) {
			return nil, 0, fmt.Errorf("at byte %d: %w", i, errRowEnd)
		}
		switch line[i] {
		case ',':
			i++
			continue
		case ')':
			i++
		default:
			return nil, 0, fmt.Errorf("at byte %d: %w", i, errBadValue)
		}
		break
	}
	if i != len(line)-1 || (line[i] != ',' && line[i] != ';') {
		return nil, 0, fmt.Errorf("at byte %d: %w", i, errRowEnd)
	}
	return vals, line[i], nil
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && b[i] == ' ' {
		i++
	}
	return i
}

// parseValue reads one literal at b[i:] and returns it with the index after it.
func parseValue(b []byte, i int) (v []byte, next int, err error) {
	if i >= len(b) {
		return nil, i, errBadValue
	}
	switch c := b[i]; {
	case c == '\'':
		return parseString(b, i)
	case (c == 'b' || c == 'B') && i+1 < len(b) && b[i+1] == '\'':
		return parseBit(b, i)
	case (c == 'x' || c == 'X') && i+1 < len(b) && b[i+1] == '\'':
		return parseQuotedHex(b, i)
	case c == '_':
		// A character set introducer: _cp932 X'8540' (a cell that kept its original bytes).
		j := i + 1
		for j < len(b) && isWord(b[j]) {
			j++
		}
		if j == i+1 || j >= len(b) || b[j] != ' ' {
			return nil, i, errBadValue
		}
		j = skipSpace(b, j)
		if j+1 < len(b) && (b[j] == 'x' || b[j] == 'X') && b[j+1] == '\'' {
			return parseQuotedHex(b, j)
		}
		if j < len(b) && b[j] == '\'' {
			return parseString(b, j)
		}
		return nil, i, errBadValue
	case c == '0' && i+1 < len(b) && (b[i+1] == 'x' || b[i+1] == 'X'):
		j := i + 2
		for j < len(b) && isHex(b[j]) {
			j++
		}
		if j < len(b) && isWord(b[j]) {
			return nil, i, errBadHex
		}
		out, err := decodeHex(b[i+2 : j])
		return out, j, err
	}
	// A bare token: NULL, a number, a float such as -0e0.
	j := i
	for j < len(b) && isBare(b[j]) {
		j++
	}
	if j == i {
		return nil, i, errBadValue
	}
	tok := b[i:j]
	if len(tok) == 4 && (tok[0]|0x20) == 'n' && (tok[1]|0x20) == 'u' && (tok[2]|0x20) == 'l' && (tok[3]|0x20) == 'l' {
		return nil, j, nil
	}
	return append([]byte{}, tok...), j, nil
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isWord(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

func isBare(c byte) bool { return isWord(c) || c == '.' || c == '+' || c == '-' }

func decodeHex(h []byte) ([]byte, error) {
	if len(h)%2 != 0 {
		return nil, errBadHex
	}
	out := make([]byte, len(h)/2)
	for k := range out {
		out[k] = unhex(h[2*k])<<4 | unhex(h[2*k+1])
	}
	return out, nil
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// parseQuotedHex reads X'..' at b[i] (the X).
func parseQuotedHex(b []byte, i int) ([]byte, int, error) {
	j := i + 2
	for j < len(b) && isHex(b[j]) {
		j++
	}
	if j >= len(b) || b[j] != '\'' {
		return nil, i, errBadHex
	}
	out, err := decodeHex(b[i+2 : j])
	return out, j + 1, err
}

// parseBit reads b'..' at b[i] (the b). A bit value is not text: it is returned as
// the bytes of the number, big endian, which is what the server holds.
func parseBit(b []byte, i int) ([]byte, int, error) {
	j := i + 2
	for j < len(b) && (b[j] == '0' || b[j] == '1') {
		j++
	}
	if j >= len(b) || b[j] != '\'' {
		return nil, i, errBadBit
	}
	bits := b[i+2 : j]
	out := make([]byte, (len(bits)+7)/8)
	for k, c := range bits {
		if c == '1' {
			pos := len(bits) - 1 - k // bit number from the least significant
			out[len(out)-1-pos/8] |= 1 << (pos % 8)
		}
	}
	return out, j + 1, nil
}

// parseString reads a quoted string at b[i] (the quote) and unescapes it the way
// the server does: a backslash escape, or a doubled quote.
func parseString(b []byte, i int) ([]byte, int, error) {
	out := []byte{}
	for j := i + 1; j < len(b); j++ {
		c := b[j]
		switch c {
		case '\'':
			if j+1 < len(b) && b[j+1] == '\'' {
				out = append(out, '\'')
				j++
				continue
			}
			return out, j + 1, nil
		case '\\':
			j++
			if j >= len(b) {
				return nil, i, errUnterminate
			}
			switch e := b[j]; e {
			case '0':
				out = append(out, 0)
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'Z':
				out = append(out, 0x1a)
			case '%', '_':
				out = append(out, '\\', e) // kept as is, as the server does
			default:
				out = append(out, e)
			}
		default:
			out = append(out, c)
		}
	}
	return nil, i, errUnterminate
}
