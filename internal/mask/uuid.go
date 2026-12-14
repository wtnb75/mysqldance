package mask

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strings"
	"sync"

	"mysqldance/internal/sqlvalue"
)

// idTypes are the column types hash_uuid and hash_ulid apply to. The width of the
// column (CHAR(36), CHAR(32), CHAR(26), BINARY(16)) is checked by Build, which
// reads the catalog's COLUMN_TYPE.
var idTypes = []string{"CHAR", "BINARY"}

// hashUUIDTransform replaces a UUID with another one that keeps its form (B-191):
// the hyphens, the case of the hex letters, the version (the 13th digit) and the
// variant (the top two bits of the 17th digit) stay, every other bit is chosen by
// HMAC-SHA256(key, the 16 bytes of the UUID). The time of a v1, v2, v6 or v7 UUID is
// replaced like the rest, so it does not leak. The hash input is the 16 bytes, not
// the text, so one UUID gives one output in a CHAR(36), a CHAR(32) and a BINARY(16)
// column, in either case. NULL stays NULL and the empty string stays empty.
//
// BreaksKeys and UniqueChecked as hash_keep_shape: two UUIDs can give one output
// (the 122 free bits are cut from a hash, and the version and variant are kept), so
// a unique index is compared after the transform. A BINARY(16) column cannot be
// part of the ordering key: checkSortable refuses it, as for hash_bytes.
var hashUUIDTransform = Transform{
	Name:          "hash_uuid",
	Types:         idTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildHashUUID,
}

// hashULIDTransform replaces a ULID: the 128 bits are chosen by HMAC-SHA256(key,
// the 16 bytes of the ULID); with keep_time the first 48 bits (the time, the first
// ten characters of the text) stay and only the other 80 bits are replaced. The
// case of the letters stays. See hashUUIDTransform for the rest.
var hashULIDTransform = Transform{
	Name:          "hash_ulid",
	Args:          []ArgDef{{Name: "keep_time", Kind: ArgBool}},
	Types:         idTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildHashULID,
}

// idForm is the representation of an identifier in a column.
type idForm int

const (
	formHyphen idForm = iota // CHAR(36): 8-4-4-4-12 hex digits
	formPlain                // CHAR(32): 32 hex digits
	formCrock                // CHAR(26): Crockford base32
	formBinary               // BINARY(16)
)

// idFormOf returns the form of a column for a transform, or an error that names
// the column and its type, never a value.
func idFormOf(transform string, c Column, wantULID bool) (idForm, error) {
	ct := strings.ToLower(strings.TrimSpace(c.ColumnType))
	var n int
	switch p := typeParams(ct); {
	case len(p) == 1:
		n = p[0]
	default:
		n = -1
	}
	switch dt := strings.ToLower(c.DataType); {
	case dt == "binary" && n == 16:
		return formBinary, nil
	case dt == "char" && !wantULID && n == 36:
		return formHyphen, nil
	case dt == "char" && !wantULID && n == 32:
		return formPlain, nil
	case dt == "char" && wantULID && n == 26:
		return formCrock, nil
	}
	want := "CHAR(36), CHAR(32) or BINARY(16)"
	if wantULID {
		want = "CHAR(26) or BINARY(16)"
	}
	return 0, fmt.Errorf("transform %q applies only to %s, but column %q is %s", transform, want, c.Name, c.ColumnType)
}

// idState is an HMAC state, kept in a pool because it is not safe for two
// goroutines and the tables of a dump are read in parallel.
type idState struct {
	h   hash.Hash
	sum [sha256.Size]byte
}

func newIDPool(key []byte) *sync.Pool {
	return &sync.Pool{New: func() any { return &idState{h: hmac.New(sha256.New, key)} }}
}

// digest returns the first 16 bytes of HMAC(key, raw).
func (s *idState) digest(raw [16]byte) (d [16]byte) {
	s.h.Reset()
	s.h.Write(raw[:])
	s.h.Sum(s.sum[:0])
	copy(d[:], s.sum[:16])
	return d
}

var (
	errIDForm    = errors.New("form")
	errIDVariant = errors.New("variant")
	errIDCase    = errors.New("case")
	errIDLength  = errors.New("length")
)

// idError turns a parse failure into a message about the column, without the value.
func idError(kind, column string, err error) error {
	switch {
	case errors.Is(err, errIDVariant):
		return fmt.Errorf("a value of column %q is not a UUID: its variant is not 10xx (RFC 9562)", column)
	case errors.Is(err, errIDCase):
		return fmt.Errorf("a value of column %q is not a %s: it mixes upper and lower case letters", column, kind)
	case errors.Is(err, errIDLength):
		return fmt.Errorf("a value of column %q is not a %s: it has the wrong length", column, kind)
	}
	return fmt.Errorf("a value of column %q is not a %s: a character or the hyphens are not where its form allows", column, kind)
}

// caseOf says whether the letters of s are upper case. Letters of both cases are
// an error (a replaced digit could not follow either); no letter at all is lower
// case, or upper when upperDefault.
func caseOf(s []byte, upperDefault bool) (upper bool, err error) {
	var up, low bool
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z':
			up = true
		case c >= 'a' && c <= 'z':
			low = true
		}
	}
	switch {
	case up && low:
		return false, errIDCase
	case up:
		return true, nil
	case low:
		return false, nil
	}
	return upperDefault, nil
}

// parseUUIDText reads the 16 bytes of a UUID written in 36 or 32 characters.
func parseUUIDText(s []byte, form idForm) (raw [16]byte, upper bool, err error) {
	want := 36
	if form == formPlain {
		want = 32
	}
	if len(s) != want {
		return raw, false, errIDLength
	}
	var digits [32]byte
	n := 0
	for i, c := range s {
		if form == formHyphen && (i == 8 || i == 13 || i == 18 || i == 23) {
			if c != '-' {
				return raw, false, errIDForm
			}
			continue
		}
		if !isHexDigit(c) {
			return raw, false, errIDForm
		}
		digits[n] = c
		n++
	}
	if upper, err = caseOf(digits[:], false); err != nil {
		return raw, false, err
	}
	if _, err := hex.Decode(raw[:], digits[:]); err != nil {
		return raw, false, errIDForm
	}
	return raw, upper, nil
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func appendUUIDText(out []byte, raw [16]byte, form idForm, upper bool) []byte {
	var digits [32]byte
	hex.Encode(digits[:], raw[:])
	if upper {
		copy(digits[:], bytes.ToUpper(digits[:]))
	}
	if form == formPlain {
		return append(out, digits[:]...)
	}
	for i, seg := range [5][2]int{{0, 8}, {8, 12}, {12, 16}, {16, 20}, {20, 32}} {
		if i > 0 {
			out = append(out, '-')
		}
		out = append(out, digits[seg[0]:seg[1]]...)
	}
	return out
}

func buildHashUUID(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "hash_uuid")
	}
	form, err := idFormOf("hash_uuid", c.Column, false)
	if err != nil {
		return nil, err
	}
	pool := newIDPool(c.Key)
	name := c.Column.Name
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		text := in.Value.Bytes()
		if len(text) == 0 {
			return in.Value, nil
		}
		var raw [16]byte
		var perr error
		upper := false
		if form == formBinary {
			if len(text) != 16 {
				return sqlvalue.Value{}, idError("UUID", name, errIDLength)
			}
			copy(raw[:], text)
		} else if raw, upper, perr = parseUUIDText(text, form); perr != nil {
			return sqlvalue.Value{}, idError("UUID", name, perr)
		}
		if raw[8]&0xC0 != 0x80 {
			return sqlvalue.Value{}, idError("UUID", name, errIDVariant)
		}
		st := pool.Get().(*idState)
		out := st.digest(raw)
		pool.Put(st)
		out[6] = raw[6]&0xF0 | out[6]&0x0F
		out[8] = raw[8]&0xC0 | out[8]&0x3F
		var b []byte
		if form == formBinary {
			b = out[:]
		} else {
			b = appendUUIDText(make([]byte, 0, len(text)), out, form, upper)
		}
		return sqlvalue.NewValue(in.Value.Type(), b, false), nil
	}, nil
}

// crockford is the alphabet of ULID text, in the order of the values 0 to 31.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// crockfordValue maps a character of either case to its value, or 0xFF.
var crockfordValue = func() (t [256]byte) {
	for i := range t {
		t[i] = 0xFF
	}
	for i := range len(crockford) {
		t[crockford[i]] = byte(i)
		if c := crockford[i]; c >= 'A' && c <= 'Z' {
			t[c+'a'-'A'] = byte(i)
		}
	}
	return t
}()

// parseULIDText reads the 128 bits of a ULID written in 26 characters.
func parseULIDText(s []byte) (raw [16]byte, upper bool, err error) {
	if len(s) != 26 {
		return raw, false, errIDLength
	}
	var hi, lo uint64
	for i, c := range s {
		v := crockfordValue[c]
		if v == 0xFF || (i == 0 && v > 7) {
			return raw, false, errIDForm
		}
		hi = hi<<5 | lo>>59
		lo = lo<<5 | uint64(v)
	}
	if upper, err = caseOf(s, true); err != nil {
		return raw, false, err
	}
	binary.BigEndian.PutUint64(raw[:8], hi)
	binary.BigEndian.PutUint64(raw[8:], lo)
	return raw, upper, nil
}

func appendULIDText(out []byte, raw [16]byte, upper bool) []byte {
	hi, lo := binary.BigEndian.Uint64(raw[:8]), binary.BigEndian.Uint64(raw[8:])
	var txt [26]byte
	for i := range 26 {
		s := uint(5 * i)
		var v uint64
		if s < 64 {
			v = lo>>s | hi<<(64-s)
		} else {
			v = hi >> (s - 64)
		}
		c := crockford[v&31]
		if !upper && c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		txt[25-i] = c
	}
	return append(out, txt[:]...)
}

func buildHashULID(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "hash_ulid")
	}
	keepTime := false
	if v, ok := c.Args["keep_time"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, errors.New("keep_time must be true or false")
		}
		keepTime = b
	}
	form, err := idFormOf("hash_ulid", c.Column, true)
	if err != nil {
		return nil, err
	}
	pool := newIDPool(c.Key)
	name := c.Column.Name
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		text := in.Value.Bytes()
		if len(text) == 0 {
			return in.Value, nil
		}
		var raw [16]byte
		var perr error
		upper := true
		if form == formBinary {
			if len(text) != 16 {
				return sqlvalue.Value{}, idError("ULID", name, errIDLength)
			}
			copy(raw[:], text)
		} else if raw, upper, perr = parseULIDText(text); perr != nil {
			return sqlvalue.Value{}, idError("ULID", name, perr)
		}
		st := pool.Get().(*idState)
		out := st.digest(raw)
		pool.Put(st)
		if keepTime {
			copy(out[:6], raw[:6])
		}
		var b []byte
		if form == formBinary {
			b = out[:]
		} else {
			b = appendULIDText(make([]byte, 0, 26), out, upper)
		}
		return sqlvalue.NewValue(in.Value.Type(), b, false), nil
	}, nil
}
