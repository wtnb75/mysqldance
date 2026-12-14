package mask

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"

	"mysqldance/internal/sqlvalue"
)

// shiftTypes are the column types shift_number applies to: the integers, DECIMAL,
// FLOAT and DOUBLE.
var shiftTypes = []string{"TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT", "DECIMAL", "FLOAT", "DOUBLE"}

// shiftNumberTransform adds noise of at most percent% to a number: the output is
// value * (1 + r) with -percent/100 <= r <= percent/100, and r comes from
// HMAC-SHA256(key, text of the value), so the same value gives the same output in
// every column, table and row. An integer is rounded to an integer and a DECIMAL
// to its D decimals (half away from zero), then kept inside the range of
// value * (1 +- percent/100), so rounding never leaves it. A result outside the
// range of the type is an error, never a silent clamp. 0 stays 0 (no ratio moves
// it) and NULL stays NULL; the sign never changes. The arithmetic is exact
// (math/big), so no digit of a DECIMAL(30,10) is lost.
//
// BreaksKeys and UniqueChecked as hash_keep_shape: two values can give one
// output, so the dump compares the rows of a unique index after the transform.
// The key is the one of the transform alone, so a domain is refused (NoDomain).
var shiftNumberTransform = Transform{
	Name:          "shift_number",
	Args:          []ArgDef{{Name: "percent", Kind: ArgScalar, Required: true}},
	Types:         shiftTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	NoDomain:      true,
	Build:         buildShiftNumber,
}

var (
	bigHundred = big.NewInt(100)
	// shiftMax is 2^64-1: the noise of a value is u/shiftMax for a 64-bit u.
	shiftMax = new(big.Int).SetUint64(math.MaxUint64)
)

func buildShiftNumber(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "shift_number")
	}
	percent, err := shiftPercent(c.Args["percent"])
	if err != nil {
		return nil, err
	}
	dt := strings.ToLower(c.Column.DataType)
	ct := strings.ToLower(c.Column.ColumnType)
	params := typeParams(ct)
	unsigned := strings.Contains(ct, "unsigned")
	colType := c.Column.ColumnType
	var finish func(res *big.Rat, lo, hi *big.Rat) (string, error)
	needsBounds := true
	switch dt {
	case "tinyint", "smallint", "mediumint", "int", "bigint":
		finish = func(res, lo, hi *big.Rat) (string, error) {
			n := clampScaled(res, lo, hi, big.NewInt(1))
			if err := checkInt(n.String(), dt, unsigned); err != nil {
				return "", fmt.Errorf("the result is out of the range of %s", colType)
			}
			return n.String(), nil
		}
	case "decimal":
		m, d := 10, 0
		switch len(params) {
		case 1:
			m = params[0]
		case 2:
			m, d = params[0], params[1]
		}
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d)), nil)
		finish = func(res, lo, hi *big.Rat) (string, error) {
			n := clampScaled(res, lo, hi, scale)
			if len(new(big.Int).Abs(n).String()) > m {
				return "", fmt.Errorf("the result is out of the range of %s", colType)
			}
			return new(big.Rat).SetFrac(n, scale).FloatString(d), nil
		}
	case "float", "double":
		needsBounds = false
		bits := 64
		if dt == "float" {
			bits = 32
		}
		finish = func(res, _, _ *big.Rat) (string, error) {
			var f float64
			if bits == 32 {
				f32, _ := res.Float32()
				f = float64(f32)
			} else {
				f, _ = res.Float64()
			}
			if math.IsInf(f, 0) || math.IsNaN(f) {
				return "", fmt.Errorf("the result is out of the range of %s", colType)
			}
			return strconv.FormatFloat(f, 'g', -1, bits), nil
		}
	default:
		return nil, fmt.Errorf("transform %q does not apply to a column of type %s", "shift_number", c.Column.TypeName)
	}
	pool := &sync.Pool{New: func() any { return hmac.New(sha256.New, c.Key) }}
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		raw := in.Value.Bytes()
		v, ok := new(big.Rat).SetString(string(raw))
		if !ok {
			return sqlvalue.Value{}, fmt.Errorf("a value of type %s is not a number", colType)
		}
		if v.Sign() == 0 {
			return in.Value, nil // no ratio moves 0
		}
		h := pool.Get().(hash.Hash)
		h.Reset()
		h.Write(raw)
		var sum [sha256.Size]byte
		h.Sum(sum[:0])
		pool.Put(h)
		u := new(big.Int).SetUint64(binary.BigEndian.Uint64(sum[:8]))
		// r = percent/100 * (2u - max) / max, so that -percent/100 <= r <= percent/100.
		r := new(big.Rat).SetFrac(new(big.Int).Sub(new(big.Int).Lsh(u, 1), shiftMax), shiftMax)
		r.Mul(r, percent)
		res := new(big.Rat).Add(big.NewRat(1, 1), r)
		res.Mul(res, v)
		var lo, hi *big.Rat
		if needsBounds {
			a := new(big.Rat).Mul(v, new(big.Rat).Sub(big.NewRat(1, 1), percent))
			b := new(big.Rat).Mul(v, new(big.Rat).Add(big.NewRat(1, 1), percent))
			if a.Cmp(b) > 0 {
				a, b = b, a
			}
			lo, hi = a, b
		}
		text, err := finish(res, lo, hi)
		if err != nil {
			return sqlvalue.Value{}, err
		}
		return sqlvalue.NewValue(in.Value.Type(), []byte(text), false), nil
	}, nil
}

// shiftPercent reads the argument percent: a number above 0 and up to 100,
// returned as the fraction percent/100.
func shiftPercent(arg any) (*big.Rat, error) {
	sc, ok := arg.(Scalar)
	if !ok {
		return nil, errors.New("percent is required")
	}
	if sc.Kind != ScalarInt && sc.Kind != ScalarFloat {
		return nil, fmt.Errorf("percent must be a number (got a %s)", sc.Kind)
	}
	p, ok := new(big.Rat).SetString(sc.Text)
	if !ok {
		return nil, errors.New("percent must be a number")
	}
	if p.Sign() <= 0 || p.Cmp(new(big.Rat).SetInt(bigHundred)) > 0 {
		return nil, errors.New("percent must be above 0 and at most 100")
	}
	return p.Quo(p, new(big.Rat).SetInt(bigHundred)), nil
}

// clampScaled rounds res to a multiple of 1/scale (half away from zero) and
// keeps it inside [lo, hi], returning it as a count of 1/scale.
func clampScaled(res, lo, hi *big.Rat, scale *big.Int) *big.Int {
	n := roundHalfAway(res, scale)
	if min := ceilScaled(lo, scale); n.Cmp(min) < 0 {
		return min
	}
	if max := floorScaled(hi, scale); n.Cmp(max) > 0 {
		return max
	}
	return n
}

// floorScaled is floor(x * scale).
func floorScaled(x *big.Rat, scale *big.Int) *big.Int {
	num := new(big.Int).Mul(x.Num(), scale)
	return num.Div(num, x.Denom()) // Euclidean division is the floor for a positive divisor
}

// ceilScaled is ceil(x * scale).
func ceilScaled(x *big.Rat, scale *big.Int) *big.Int {
	num := new(big.Int).Mul(x.Num(), scale)
	num.Neg(num)
	num.Div(num, x.Denom())
	return num.Neg(num)
}

// roundHalfAway is x * scale rounded to an integer, halves away from zero.
func roundHalfAway(x *big.Rat, scale *big.Int) *big.Int {
	num := new(big.Int).Mul(new(big.Int).Abs(x.Num()), scale)
	den := x.Denom()
	// floor((2*num + den) / (2*den))
	num.Lsh(num, 1)
	num.Add(num, den)
	q := num.Div(num, new(big.Int).Lsh(den, 1))
	if x.Sign() < 0 {
		q.Neg(q)
	}
	return q
}
