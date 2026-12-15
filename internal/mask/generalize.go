package mask

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"

	"mysqldance/internal/sqlvalue"
)

// The generalizing transforms (B-198) lower the precision of a value instead of
// hiding it: generalize_date cuts a date to the year or the month, bucket cuts a
// number to a multiple of a size, keep_prefix keeps the first characters of a
// string. They reduce the number of distinct values, so they are BreaksKeys and
// UniqueChecked as hash_keep_shape: a collision on a unique index stops the dump,
// and the two sides of a foreign key need the same rule and arguments. None of
// them has a BuildLeaf, so none can be used under paths.

// generalizeDateTransform cuts a DATE, DATETIME or TIMESTAMP to the start of its
// year, month or day. The time of day of a DATETIME or TIMESTAMP becomes
// 00:00:00 (and the fraction, if the column has one, 0s). No key is used.
var generalizeDateTransform = Transform{
	Name:          "generalize_date",
	Args:          []ArgDef{{Name: "unit", Kind: ArgString, Required: true}},
	Types:         []string{"DATE", "DATETIME", "TIMESTAMP"},
	Version:       1,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildGeneralizeDate,
}

// bucketTransform cuts an integer or DECIMAL down to a multiple of size (toward
// minus infinity, so -3 with size 10 is -10 and every bucket has the same width).
// No key is used.
var bucketTransform = Transform{
	Name:          "bucket",
	Args:          []ArgDef{{Name: "size", Kind: ArgScalar, Required: true}},
	Types:         []string{"TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT", "DECIMAL"},
	Version:       1,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildBucket,
}

// keepPrefixTransform keeps the first n characters of a string and replaces the
// rest as hash_keep_shape does (same class, same length in bytes and characters),
// from HMAC(key, whole value). A value of n characters or fewer has nothing left
// to hide beyond the prefix, so the whole value is replaced.
var keepPrefixTransform = Transform{
	Name:          "keep_prefix",
	Args:          []ArgDef{{Name: "n", Kind: ArgInt, Required: true}},
	Types:         shapeTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildKeepPrefix,
}

func buildGeneralizeDate(c BuildContext) (Func, error) {
	unit, _ := c.Args["unit"].(string)
	switch unit {
	case "year", "month", "day":
	default:
		return nil, errors.New("unit must be year, month or day")
	}
	dt := strings.ToLower(c.Column.DataType)
	if dt != "date" && dt != "datetime" && dt != "timestamp" {
		return nil, fmt.Errorf("transform %q does not apply to a column of type %s", "generalize_date", c.Column.TypeName)
	}
	name, typeName := c.Column.Name, c.Column.TypeName
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		out, ok := generalizeDate(in.Value.Bytes(), dt == "date", unit)
		if !ok {
			return sqlvalue.Value{}, fmt.Errorf("a value of column %q is not a valid %s", name, typeName)
		}
		return sqlvalue.NewValue(in.Value.Type(), out, false), nil
	}, nil
}

// generalizeDate cuts raw (the text of a DATE, or of a DATETIME or TIMESTAMP
// with an optional fraction) to the unit. It reports false for a text that is not
// a valid date, a zero date included.
func generalizeDate(raw []byte, dateOnly bool, unit string) ([]byte, bool) {
	if len(raw) < 10 || !validDate(raw[:10]) {
		return nil, false
	}
	out := make([]byte, 0, len(raw))
	switch unit {
	case "year":
		out = append(out, raw[:4]...)
		out = append(out, "-01-01"...)
	case "month":
		out = append(out, raw[:7]...)
		out = append(out, "-01"...)
	default:
		out = append(out, raw[:10]...)
	}
	if dateOnly {
		if len(raw) != 10 {
			return nil, false
		}
		return out, true
	}
	// "hh:mm:ss" and an optional ".ffffff" follow the date after one space.
	if len(raw) < 19 || raw[10] != ' ' || !validTime(raw[11:19]) {
		return nil, false
	}
	rest := raw[19:]
	if len(rest) > 0 {
		if rest[0] != '.' || len(rest) == 1 || len(rest) > 7 {
			return nil, false
		}
		for _, b := range rest[1:] {
			if b < '0' || b > '9' {
				return nil, false
			}
		}
	}
	out = append(out, " 00:00:00"...)
	if len(rest) > 0 {
		out = append(out, '.')
		out = append(out, strings.Repeat("0", len(rest)-1)...)
	}
	return out, true
}

// validDate checks "YYYY-MM-DD": a month from 1 to 12 and a day that the month has.
func validDate(b []byte) bool {
	if len(b) != 10 || b[4] != '-' || b[7] != '-' {
		return false
	}
	num := func(s []byte) (int, bool) {
		n := 0
		for _, c := range s {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
		}
		return n, true
	}
	y, ok1 := num(b[:4])
	m, ok2 := num(b[5:7])
	d, ok3 := num(b[8:])
	if !ok1 || !ok2 || !ok3 || m < 1 || m > 12 || d < 1 {
		return false
	}
	days := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}[m-1]
	if m == 2 && y%4 == 0 && (y%100 != 0 || y%400 == 0) {
		days = 29
	}
	return d <= days
}

// validTime checks "hh:mm:ss" (a TIMESTAMP and a DATETIME hold no more than 23:59:59).
func validTime(b []byte) bool {
	if len(b) != 8 || b[2] != ':' || b[5] != ':' {
		return false
	}
	two := func(s []byte, max int) bool {
		return s[0] >= '0' && s[0] <= '9' && s[1] >= '0' && s[1] <= '9' && int(s[0]-'0')*10+int(s[1]-'0') <= max
	}
	return two(b[:2], 23) && two(b[3:5], 59) && two(b[6:], 59)
}

func buildBucket(c BuildContext) (Func, error) {
	sc, ok := c.Args["size"].(Scalar)
	if !ok {
		return nil, errors.New("size is required")
	}
	if sc.Kind != ScalarInt && sc.Kind != ScalarFloat {
		return nil, fmt.Errorf("size must be a number (got a %s)", sc.Kind)
	}
	size, ok := parsePlainNumber(sc.Text)
	if !ok {
		return nil, errors.New("size must be a number")
	}
	if size.Sign() <= 0 {
		return nil, errors.New("size must be above 0")
	}
	dt := strings.ToLower(c.Column.DataType)
	ct := strings.ToLower(c.Column.ColumnType)
	unsigned := strings.Contains(ct, "unsigned")
	colType := c.Column.ColumnType
	var finish func(q *big.Rat) (string, error) // q is the bucket, a multiple of size
	wholeOnly := false
	switch dt {
	case "tinyint", "smallint", "mediumint", "int", "bigint":
		if !size.IsInt() {
			return nil, fmt.Errorf("size must be a whole number for a column of type %s", colType)
		}
		wholeOnly = true
		finish = func(q *big.Rat) (string, error) {
			s := q.Num().String()
			if err := checkInt(s, dt, unsigned); err != nil {
				return "", fmt.Errorf("the result is out of the range of %s", colType)
			}
			return s, nil
		}
	case "decimal":
		m, d := 10, 0
		params := typeParams(ct)
		switch len(params) {
		case 1:
			m = params[0]
		case 2:
			m, d = params[0], params[1]
		}
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d)), nil)
		if !new(big.Rat).Mul(size, new(big.Rat).SetInt(scale)).IsInt() {
			return nil, fmt.Errorf("size has more decimals than the %d of %s", d, colType)
		}
		finish = func(q *big.Rat) (string, error) {
			n := new(big.Int).Mul(q.Num(), scale)
			n.Quo(n, q.Denom()) // exact: size has at most d decimals
			if len(new(big.Int).Abs(n).String()) > m {
				return "", fmt.Errorf("the result is out of the range of %s", colType)
			}
			return q.FloatString(d), nil
		}
	default:
		return nil, fmt.Errorf("transform %q does not apply to a column of type %s", "bucket", c.Column.TypeName)
	}
	name := c.Column.Name
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		v, ok := parsePlainNumber(string(in.Value.Bytes()))
		if !ok || (wholeOnly && !v.IsInt()) {
			return sqlvalue.Value{}, fmt.Errorf("a value of column %q is not a number", name)
		}
		// floor(v / size) * size; Euclidean division is the floor for a positive divisor.
		ratio := new(big.Rat).Quo(v, size)
		k := new(big.Int).Div(ratio.Num(), ratio.Denom())
		text, err := finish(new(big.Rat).Mul(new(big.Rat).SetInt(k), size))
		if err != nil {
			return sqlvalue.Value{}, fmt.Errorf("column %q: %w", name, err)
		}
		return sqlvalue.NewValue(in.Value.Type(), []byte(text), false), nil
	}, nil
}

// parsePlainNumber reads an optionally signed decimal number made of digits and at
// most one point (no exponent, no fraction like 1/2, which big.Rat would take).
func parsePlainNumber(s string) (*big.Rat, bool) {
	t := strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	if t == "" {
		return nil, false
	}
	points := 0
	for i := 0; i < len(t); i++ {
		switch c := t[i]; {
		case c >= '0' && c <= '9':
		case c == '.':
			points++
		default:
			return nil, false
		}
	}
	if points > 1 || t == "." {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// keepPrefixMaxText is the largest n for a TEXT column.
const keepPrefixMaxText = 65535

func buildKeepPrefix(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "keep_prefix")
	}
	n64, _ := c.Args["n"].(int64)
	if n64 < 1 {
		return nil, errors.New("n must be at least 1")
	}
	dt := strings.ToLower(c.Column.DataType)
	if dt == "char" || dt == "varchar" {
		if p := typeParams(c.Column.ColumnType); len(p) == 1 && n64 >= int64(p[0]) {
			return nil, fmt.Errorf("n must be smaller than the length %d of column %q (a value that short is replaced whole)", p[0], c.Column.Name)
		}
	} else if n64 > keepPrefixMaxText {
		return nil, fmt.Errorf("n must be at most %d", keepPrefixMaxText)
	}
	n := int(n64)
	charset := c.Column.CharacterSet
	wideOK := wideCharset(charset)
	pool := newShapePool(c.Key)
	name := c.Column.Name
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		raw := in.Value.Bytes()
		if len(raw) == 0 {
			return in.Value, nil
		}
		st := pool.Get().(*shapeState)
		out, err := st.keepPrefix(raw, n, wideOK)
		pool.Put(st)
		if err != nil {
			if errors.Is(err, errShapeUTF8) {
				return sqlvalue.Value{}, fmt.Errorf("a value of column %q is not valid UTF-8, so its length cannot be kept", name)
			}
			if errors.Is(err, errShapeCharset) {
				return sqlvalue.Value{}, fmt.Errorf("a value of column %q has a character other than ASCII in the part to replace, but the character set %s of the column is not known to hold the characters that would replace it (only utf8mb4, utf8mb3 and utf8 are)", name, charset)
			}
			return sqlvalue.Value{}, fmt.Errorf("column %q: %w", name, err)
		}
		return sqlvalue.NewValue(in.Value.Type(), out, false), nil
	}, nil
}

// keepPrefix keeps the first n characters of raw and replaces the others (all of
// them when raw has no more than n). The key stream is that of the whole value, so
// two values with one tail but other heads do not get one replacement.
func (s *shapeState) keepPrefix(raw []byte, n int, wideOK bool) ([]byte, error) {
	if !utf8.Valid(raw) {
		return nil, errShapeUTF8
	}
	cut, count := 0, 0
	for cut < len(raw) && count < n {
		_, w := utf8.DecodeRune(raw[cut:])
		cut += w
		count++
	}
	if count < n || cut == len(raw) {
		return s.shape(raw, wideOK)
	}
	s.start()
	out := make([]byte, 0, len(raw))
	out = append(out, raw[:cut]...)
	for i := cut; i < len(raw); {
		r, w := utf8.DecodeRune(raw[i:])
		i += w
		if r >= utf8.RuneSelf && !wideOK {
			return nil, errShapeCharset
		}
		out = s.appendShaped(out, r, raw)
	}
	return out, nil
}
