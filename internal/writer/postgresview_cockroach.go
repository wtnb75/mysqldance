package writer

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"mysqldance/internal/source"
)

// pgTypeClass is the type of an operand, for CockroachDB's refusal of IN lists
// of mixed types (B-296). Unknown means it cannot be told from the view text.
type pgTypeClass int

const (
	pgTypeUnknown pgTypeClass = iota
	pgTypeAny                 // NULL
	pgTypeBoolean
	pgTypeInteger // the three number types, narrowest first
	pgTypeDecimal
	pgTypeFloat
	pgTypeDate // the three date and time types, narrowest first
	pgTypeTimestamp
	pgTypeTimestamptz
	pgTypeText
	pgTypeJSON
	pgTypeBinary
	pgTypeInterval
	pgTypeBit
)

// family returns the narrowest type of the types that CockroachDB can compare
// with k. Within a family, the order of the constants matters.
func (k pgTypeClass) family() pgTypeClass {
	switch k {
	case pgTypeDecimal, pgTypeFloat:
		return pgTypeInteger
	case pgTypeTimestamp, pgTypeTimestamptz:
		return pgTypeDate
	}
	return k
}

func (k pgTypeClass) phrase() string {
	switch k {
	case pgTypeBoolean:
		return "a boolean"
	case pgTypeInteger:
		return "an integer"
	case pgTypeDecimal:
		return "a decimal number"
	case pgTypeFloat:
		return "a floating-point number"
	case pgTypeDate:
		return "a date"
	case pgTypeTimestamp:
		return "a timestamp"
	case pgTypeTimestamptz:
		return "a timestamp with time zone"
	case pgTypeText:
		return "a string"
	case pgTypeJSON:
		return "JSON"
	case pgTypeBinary:
		return "binary data"
	case pgTypeInterval:
		return "an interval"
	case pgTypeBit:
		return "a bit string"
	}
	return "a value"
}

// pgColumnKind classifies a table column by the PostgreSQL type that
// pgColumnType gives it, as CockroachDB sees it.
func pgColumnKind(c source.ColumnDef) pgTypeClass {
	if isPGBoolean(c) {
		return pgTypeBoolean
	}
	typ, _, err := pgColumnType(c)
	if err != nil {
		return pgTypeUnknown
	}
	switch name, _, _ := strings.Cut(typ, "("); name {
	case "smallint", "integer", "bigint":
		return pgTypeInteger
	case "numeric":
		return pgTypeDecimal
	case "real", "double precision":
		return pgTypeFloat
	case "varchar", "text":
		return pgTypeText
	case "json":
		return pgTypeJSON
	case "bytea":
		return pgTypeBinary
	case "date":
		return pgTypeDate
	case "timestamp":
		return pgTypeTimestamp
	case "timestamptz":
		return pgTypeTimestamptz
	case "interval":
		return pgTypeInterval
	case "bit":
		return pgTypeBit
	}
	return pgTypeUnknown
}

// pgNumberKind classifies a number literal. CockroachDB takes 2.0 and 1e3 as
// integers.
func pgNumberKind(text string) pgTypeClass {
	if r, ok := new(big.Rat).SetString(text); ok && r.IsInt() {
		return pgTypeInteger
	}
	return pgTypeDecimal
}

// checkCockroachDBInList refuses a view with an IN list that CockroachDB cannot
// type, which PostgreSQL does not always refuse (for example NULL IN (flag, 1);
// see B-296). caution is what CockroachDB may refuse.
func checkCockroachDBInList(toks []viewTok, resolved map[*viewTok]pgColumn, env *pgViewEnv) (reason string, cautions []string) {
	m := newPGMixed(toks, resolved, env)
	for i := range m.sig {
		if !m.sig.word(i, "in") || !m.sig.op(i+1, "(") {
			continue
		}
		left, list := m.predicateLeft(i), m.inElements(i)
		if reason := cockroachINRefusal(left, list); reason != "" {
			return "the IN list " + reason + ", which CockroachDB does not allow", nil
		}
		// judge cautions a boolean column on the left; NULL on the left
		// leaves the elements to be typed by each other.
		if left.kind == pgTypeAny &&
			slices.ContainsFunc(list, func(o pgOperand) bool { return o.kind == pgTypeBoolean }) &&
			slices.ContainsFunc(list, func(o pgOperand) bool { return o.kind == pgTypeUnknown }) {
			c := pgMayRefusePrefix + "the IN list has a boolean next to a value whose type is not known"
			if !slices.Contains(cautions, c) {
				cautions = append(cautions, c)
			}
		}
	}
	return "", cautions
}

// cockroachINRefusal tells why CockroachDB cannot type "left IN (list)".
// Measured on v26.4.0 with all lists of up to three operands: the columns type
// the list from left to right, so a column must not be narrower than one before
// it; a column on the left must not be wider than the first one, and a literal
// on the left not wider than the widest one; and a list that stays an integer
// list takes no fraction. All operands must be of one family.
func cockroachINRefusal(left pgOperand, list []pgOperand) string {
	known := func(o pgOperand) bool { return o.kind != pgTypeUnknown && o.kind != pgTypeAny }
	anchor := slices.IndexFunc(list, func(o pgOperand) bool { return o.column && known(o) })
	first := anchor
	if first < 0 {
		first = slices.IndexFunc(list, known)
	}
	if first < 0 {
		return ""
	}
	typ := list[first].kind
	for _, o := range list {
		if known(o) && o.kind.family() != typ.family() {
			return fmt.Sprintf("mixes %s and %s", typ.phrase(), o.kind.phrase())
		}
	}
	if known(left) && left.kind.family() != typ.family() {
		return fmt.Sprintf("compares %s with %s", left.kind.phrase(), typ.phrase())
	}
	// An expression may widen the type, and one before the first column may
	// set it.
	opaque := func(o pgOperand) bool { return o.kind == pgTypeUnknown && !o.str }
	fraction := slices.ContainsFunc(list, func(o pgOperand) bool { return !o.column && o.kind == pgTypeDecimal })
	if anchor < 0 {
		if fraction && left.column && left.kind == pgTypeInteger && !slices.ContainsFunc(list, opaque) {
			return "compares an integer with a fraction"
		}
		return ""
	}
	if slices.ContainsFunc(list[:anchor], opaque) {
		return ""
	}
	widest := typ
	for _, o := range list[anchor+1:] {
		if o.column && known(o) {
			if o.kind < widest {
				return fmt.Sprintf("has %s after %s", o.kind.phrase(), widest.phrase())
			}
			widest = o.kind
		}
	}
	if known(left) && left.column && left.kind > typ {
		return fmt.Sprintf("compares %s with %s", left.kind.phrase(), typ.phrase())
	}
	if slices.ContainsFunc(list, opaque) {
		return ""
	}
	if known(left) && !left.column && left.kind > widest {
		return fmt.Sprintf("compares %s with %s", left.kind.phrase(), widest.phrase())
	}
	if fraction && widest == pgTypeInteger {
		return "mixes an integer and a fraction"
	}
	return ""
}
