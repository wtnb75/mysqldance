package mask

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math"
	"strings"
	"sync"

	"mysqldance/internal/sqlvalue"
)

// shiftDateTransform moves a DATE, DATETIME or TIMESTAMP by a deterministic
// number of days in [-days, days]. The number is chosen by
// HMAC-SHA256(key, text) where text is the value of the `by` column in the same
// row as it was read (before any rule of the table changed it), or the shifted
// value itself when `by` is not given or is NULL. The key is the one of the
// transform alone (NoDomain), so the same salt and the same `by` value give the
// same number of days in every column and table. The time of day and the
// fraction of a DATETIME or TIMESTAMP stay as they were.
//
// A zero date (0000-00-00, and 0000-00-00 00:00:00 for a datetime or timestamp)
// and NULL stay as they are. An incomplete date (a month or day of 0), a date
// that is not valid, or a result outside the range of the type is an error, never
// a silent clamp. BreaksKeys and UniqueChecked as generalize_date: two values
// can give one output, so a UNIQUE index is compared after the transform.
var shiftDateTransform = Transform{
	Name: "shift_date",
	Args: []ArgDef{
		{Name: "days", Kind: ArgInt, Required: true},
		{Name: "by", Kind: ArgString},
	},
	Types:         []string{"DATE", "DATETIME", "TIMESTAMP"},
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	NoDomain:      true,
	ColumnArg:     "by",
	Build:         buildShiftDate,
}

// shiftDateDaysMax is the largest days argument. It is far more than any date
// in the range of a DATE can move, and keeps 2*days+1 within an int64.
const shiftDateDaysMax = (math.MaxInt64 - 1) / 2

// The first and last day of the DATE/DATETIME/TIMESTAMP range a dump can write.
var (
	shiftDateMinDay = daysFromCivil(1000, 1, 1)
	shiftDateMaxDay = daysFromCivil(9999, 12, 31)
)

func buildShiftDate(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "shift_date")
	}
	days, ok := c.Args["days"].(int64)
	if !ok {
		return nil, errors.New("days is required")
	}
	if days < 1 {
		return nil, errors.New("days must be a whole number above 0")
	}
	if days > shiftDateDaysMax {
		return nil, errors.New("days is too large")
	}
	dt := strings.ToLower(c.Column.DataType)
	if dt != "date" && dt != "datetime" && dt != "timestamp" {
		return nil, fmt.Errorf("transform %q does not apply to a column of type %s", "shift_date", c.Column.TypeName)
	}
	byIndex := -1
	if raw, given := c.Args["by"]; given {
		byName, _ := raw.(string)
		if byName == "" {
			return nil, errors.New("by must name a column")
		}
		if strings.EqualFold(byName, c.Column.Name) {
			return nil, fmt.Errorf("column %q cannot be shifted by itself", c.Column.Name)
		}
		byCol := columnOf(c.Columns, byName)
		if byCol.Index < 0 {
			return nil, fmt.Errorf("no such column %q in table %q to shift by (a generated column is not output, so it cannot be used)", byName, c.Table)
		}
		byIndex = byCol.Index
	}
	name, typeName := c.Column.Name, c.Column.TypeName
	span := uint64(2*days + 1)
	pool := &sync.Pool{New: func() any { return hmac.New(sha256.New, c.Key) }}
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		raw := in.Value.Bytes()
		p, ok := parseShiftDate(raw, dt)
		if !ok {
			return sqlvalue.Value{}, fmt.Errorf("a value of column %q is not a valid %s", name, typeName)
		}
		if p.zero {
			return in.Value, nil
		}
		src := raw
		if byIndex >= 0 {
			if v := in.Row[byIndex]; !v.IsNull() {
				src = v.Bytes()
			}
		}
		h := pool.Get().(hash.Hash)
		h.Reset()
		_, _ = h.Write(src)
		var sum [sha256.Size]byte
		h.Sum(sum[:0])
		pool.Put(h)
		u := binary.BigEndian.Uint64(sum[:8])
		offset := int64(u%span) - days

		dayNum := daysFromCivil(p.y, p.m, p.d)
		target, inRange := shiftDateAdd(dayNum, offset)
		if !inRange {
			return sqlvalue.Value{}, fmt.Errorf("the result of column %q is out of the range of %s", name, typeName)
		}
		if dt == "timestamp" {
			sec := target*86400 + p.hour*3600 + p.minute*60 + p.second
			if sec < 1 || sec > math.MaxInt32 || (sec == math.MaxInt32 && p.fracNonZero) {
				return sqlvalue.Value{}, fmt.Errorf("the result of column %q is out of the range of %s", name, typeName)
			}
		}
		y, m, d := civilFromDays(target)
		out := make([]byte, 0, len(raw))
		out = appendPadded(out, y, 4)
		out = append(out, '-')
		out = appendPadded(out, m, 2)
		out = append(out, '-')
		out = appendPadded(out, d, 2)
		if dt != "date" {
			out = append(out, p.tail...)
		}
		return sqlvalue.NewValue(in.Value.Type(), out, false), nil
	}, nil
}

// shiftDateParts is what parseShiftDate reads from a value.
type shiftDateParts struct {
	y, m, d              int64
	tail                 []byte // the time and fraction, from the space on (datetime)
	hour, minute, second int64
	fracNonZero          bool
	zero                 bool
}

// parseShiftDate checks raw as the text of a DATE, DATETIME or TIMESTAMP. A zero
// date (all of year, month and day 0) is reported as zero, not as an error; a
// month or day of 0 with anything else nonzero, an invalid calendar date, an
// invalid time and malformed text are errors.
func parseShiftDate(raw []byte, dt string) (shiftDateParts, bool) {
	var p shiftDateParts
	if dt == "date" {
		if len(raw) != 10 {
			return p, false
		}
	} else {
		if len(raw) < 19 || raw[10] != ' ' || !validTime(raw[11:19]) {
			return p, false
		}
		if len(raw) > 19 {
			if raw[19] != '.' || len(raw) < 21 || len(raw) > 26 {
				return p, false
			}
			for _, c := range raw[20:] {
				if c < '0' || c > '9' {
					return p, false
				}
				if c != '0' {
					p.fracNonZero = true
				}
			}
		}
	}
	y, m, d, ok := parseYMD(raw[:10])
	if !ok {
		return p, false
	}
	if dt != "date" {
		p.hour = int64(raw[11]-'0')*10 + int64(raw[12]-'0')
		p.minute = int64(raw[14]-'0')*10 + int64(raw[15]-'0')
		p.second = int64(raw[17]-'0')*10 + int64(raw[18]-'0')
	}
	if y == 0 && m == 0 && d == 0 {
		// A zero date stays as it is; for a datetime or timestamp every part must
		// be zero too (a time of 00:00:00 and a zero fraction).
		if dt == "date" || (p.hour == 0 && p.minute == 0 && p.second == 0 && !p.fracNonZero) {
			p.zero = true
			return p, true
		}
		return p, false
	}
	if m == 0 || d == 0 || !validDate(raw[:10]) {
		return p, false
	}
	p.y, p.m, p.d = y, m, d
	if dt != "date" {
		p.tail = raw[10:]
	}
	return p, true
}

// parseYMD reads the digits of "YYYY-MM-DD" without checking the calendar.
func parseYMD(b []byte) (y, m, d int64, ok bool) {
	if len(b) != 10 || b[4] != '-' || b[7] != '-' {
		return 0, 0, 0, false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if b[i] < '0' || b[i] > '9' {
			return 0, 0, 0, false
		}
	}
	num := func(from, to int) int64 {
		var n int64
		for _, i := range []int{from, to} {
			n = n*10 + int64(b[i]-'0')
		}
		return n
	}
	y = num(0, 1)*100 + num(2, 3)
	m = num(5, 6)
	d = num(8, 9)
	return y, m, d, true
}

// shiftDateAdd adds offset days to dayNum when the result stays inside the range
// of a DATE (1000-01-01 to 9999-12-31). The comparisons avoid overflow for any
// offset the transform can choose.
func shiftDateAdd(dayNum, offset int64) (int64, bool) {
	if offset > 0 {
		if offset > shiftDateMaxDay-dayNum {
			return 0, false
		}
	} else if offset < 0 {
		if -offset > dayNum-shiftDateMinDay {
			return 0, false
		}
	}
	return shiftDateInRange(dayNum + offset)
}

func shiftDateInRange(day int64) (int64, bool) {
	if day < shiftDateMinDay || day > shiftDateMaxDay {
		return 0, false
	}
	return day, true
}

// daysFromCivil returns the number of days from 1970-01-01 to y-m-d (proleptic
// Gregorian). It is exact for every year of a DATE, including year 0.
func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	era := floorDiv(y, 400)
	yoe := y - era*400
	mp := m - 3
	if m <= 2 {
		mp = m + 9
	}
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

// civilFromDays is the inverse of daysFromCivil.
func civilFromDays(z int64) (y, m, d int64) {
	z += 719468
	era := floorDiv(z, 146097)
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y = yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	if mp >= 10 {
		m = mp - 9
	} else {
		m = mp + 3
	}
	if m <= 2 {
		y++
	}
	return y, m, d
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// appendPadded appends n as width decimal digits (n is within 0 to 10^width-1).
func appendPadded(out []byte, n int64, width int) []byte {
	for i := width - 1; i >= 0; i-- {
		out = append(out, byte('0'+n/exp10(i)%10))
	}
	return out
}

func exp10(n int) int64 {
	v := int64(1)
	for ; n > 0; n-- {
		v *= 10
	}
	return v
}
