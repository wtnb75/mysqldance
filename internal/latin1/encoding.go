package latin1

import (
	"errors"
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
)

// Encoding is the character encoding of the bytes in a latin1 column that a run
// reads as text with --latin1-as (B-260, design 14.9.4).
type Encoding string

const (
	// UTF8 is the bytes as valid UTF-8 (the original --latin1-as-utf8).
	UTF8 Encoding = "utf8"
	// CP932 is Shift_JIS as Windows code page 932, decoded with x/text's table.
	CP932 Encoding = "cp932"
	// EUCJP is EUC-JP, decoded with x/text's table (which differs from the
	// server's ujis in some codes; see the README and design 14.9.2).
	EUCJP Encoding = "eucjp"
)

// ParseEncoding returns the Encoding that text names: utf8, cp932 or eucjp.
func ParseEncoding(text string) (Encoding, error) {
	switch e := Encoding(text); e {
	case UTF8, CP932, EUCJP:
		return e, nil
	default:
		return "", fmt.Errorf("encoding %q is not one of utf8, cp932 or eucjp", text)
	}
}

// Name returns the name of e for messages: UTF-8, cp932 or EUC-JP.
func (e Encoding) Name() string {
	switch e {
	case UTF8:
		return "UTF-8"
	case CP932:
		return "cp932"
	case EUCJP:
		return "EUC-JP"
	}
	return string(e)
}

// Decode returns b, the bytes of a latin1 column read as e, as its text in UTF-8.
// For UTF-8 it checks utf8.Valid, the check of --latin1-as-utf8 (B-126): valid
// UTF-8 is returned as it is. For cp932 and EUC-JP it decodes with x/text and
// fails on a byte sequence the table does not define (the decoder would give
// U+FFFD, which covers the user-defined characters of cp932), and on any
// decoded U+FFFD or C1 control character (U+0080 to U+009F), as design 14.9.1
// requires. The error names the encoding and never holds b.
func Decode(e Encoding, b []byte) ([]byte, error) {
	switch e {
	case UTF8:
		if !utf8.Valid(b) {
			return nil, errors.New("the value is not valid UTF-8")
		}
		return b, nil
	case CP932:
		return decodeJapanese(CP932.Name(), japanese.ShiftJIS, b)
	case EUCJP:
		return decodeJapanese(EUCJP.Name(), japanese.EUCJP, b)
	default:
		return nil, fmt.Errorf("unknown encoding %q", string(e))
	}
}

func decodeJapanese(name string, enc encoding.Encoding, b []byte) ([]byte, error) {
	out, err := enc.NewDecoder().Bytes(b)
	if err != nil {
		return nil, fmt.Errorf("the value is not valid %s: %w", name, err)
	}
	for i := 0; i < len(out); {
		r, size := utf8.DecodeRune(out[i:])
		if r == utf8.RuneError || (r >= 0x80 && r <= 0x9f) {
			return nil, fmt.Errorf("the value is not valid %s", name)
		}
		i += size
	}
	return out, nil
}
