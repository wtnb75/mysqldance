package mask

import (
	"bytes"
	"errors"
	"fmt"
	"unicode/utf8"

	"mysqldance/internal/sqlvalue"
)

// hashKeepPartTransform keeps a part of a value as it is (the first keep_first
// characters, the last keep_last characters, and with keep_domain everything from
// the last "@" on) and replaces the rest the way hash_keep_shape does: each
// character by another of its class, so the length in characters and in bytes stays.
// The characters to write come from HMAC(key, the whole value), so two values that
// share the kept part but differ elsewhere give different outputs. When nothing
// would be replaced (the value has no more characters than keep_first + keep_last,
// or the kept parts cover it), the whole value is replaced and nothing is kept: a
// value never passes through as it was. NULL stays NULL and the empty string stays
// empty.
//
// The kept part is in the output in plain text. Flags as hash_keep_shape: BreaksKeys
// and UniqueChecked, a domain is allowed, and a JSON string under a path is
// transformed the same way.
var hashKeepPartTransform = Transform{
	Name: "hash_keep_part",
	Args: []ArgDef{
		{Name: "keep_first", Kind: ArgInt},
		{Name: "keep_last", Kind: ArgInt},
		{Name: "keep_domain", Kind: ArgBool},
	},
	Types:         shapeTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildHashKeepPart,
	BuildLeaf:     buildKeepPartLeaf,
}

var errKeepPartNoAt = errors.New("no @")

func buildHashKeepPart(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "hash_keep_part")
	}
	var first, last int64
	var domain bool
	for _, a := range []struct {
		name string
		dst  *int64
	}{{"keep_first", &first}, {"keep_last", &last}} {
		name, dst := a.name, a.dst
		if v, ok := c.Args[name]; ok {
			n, isInt := v.(int64)
			if !isInt {
				return nil, fmt.Errorf("%s must be an integer", name)
			}
			if n < 0 {
				return nil, fmt.Errorf("%s must be 0 or more", name)
			}
			*dst = n
		}
	}
	if v, ok := c.Args["keep_domain"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, errors.New("keep_domain must be true or false")
		}
		domain = b
	}
	if first == 0 && last == 0 && !domain {
		return nil, errors.New("transform \"hash_keep_part\" needs keep_first, keep_last or keep_domain to keep something (use hash_keep_shape to keep nothing)")
	}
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
		out, err := st.keepPart(raw, wideOK, first, last, domain)
		pool.Put(st)
		if err != nil {
			switch {
			case errors.Is(err, errShapeUTF8):
				return sqlvalue.Value{}, fmt.Errorf("a value of column %q is not valid UTF-8, so its length cannot be kept", name)
			case errors.Is(err, errShapeCharset):
				return sqlvalue.Value{}, fmt.Errorf("a value of column %q has a character other than ASCII to replace, but the character set %s of the column is not known to hold the characters that would replace it (only utf8mb4, utf8mb3 and utf8 are)", name, charset)
			case errors.Is(err, errKeepPartNoAt):
				return sqlvalue.Value{}, fmt.Errorf("a value of column %q has no @, so keep_domain cannot find the domain", name)
			}
			return sqlvalue.Value{}, fmt.Errorf("column %q: %w", name, err)
		}
		return sqlvalue.NewValue(in.Value.Type(), out, false), nil
	}, nil
}

// buildKeepPartLeaf applies hash_keep_part to the JSON strings a path reaches.
func buildKeepPartLeaf(c BuildContext) (LeafFunc, error) {
	fn, err := buildHashKeepPart(c)
	if err != nil {
		return nil, err
	}
	return func(in Leaf) (Leaf, error) {
		if in.Kind != LeafString {
			return Leaf{}, fmt.Errorf("hash_keep_part can only be used on a JSON string, but the value is %s", in.Kind)
		}
		v, err := fn(Input{Value: sqlvalue.NewValue("VARCHAR", in.Text, false)})
		if err != nil {
			return Leaf{}, err
		}
		return Leaf{Kind: LeafString, Text: v.Bytes()}, nil
	}, nil
}

// keepPart returns raw with every character outside the kept parts replaced. The
// key stream is the one of HMAC(key, raw), read only for the characters replaced.
func (s *shapeState) keepPart(raw []byte, wideOK bool, first, last int64, domain bool) ([]byte, error) {
	if !utf8.Valid(raw) {
		return nil, errShapeUTF8
	}
	n := int64(utf8.RuneCount(raw))
	// The characters [first, lim) are replaced, and the ones from domainAt on are
	// kept as the domain.
	lim := n - last
	if domain {
		at := bytes.LastIndexByte(raw, '@')
		if at < 0 {
			return nil, errKeepPartNoAt
		}
		if d := int64(utf8.RuneCount(raw[:at])); d < lim {
			lim = d
		}
	}
	if first >= lim {
		// Nothing would be replaced: replace it all instead of passing the value on.
		first, lim = 0, n
	}
	s.start()
	out := make([]byte, 0, len(raw))
	var idx int64
	for i := 0; i < len(raw); idx++ {
		r, w := utf8.DecodeRune(raw[i:])
		i += w
		if idx < first || idx >= lim {
			out = append(out, raw[i-w:i]...)
			continue
		}
		if r >= utf8.RuneSelf && !wideOK {
			return nil, errShapeCharset
		}
		out = s.appendShaped(out, r, raw)
	}
	return out, nil
}
