package writer

import (
	"slices"
	"strings"

	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// A CHECK constraint is enforced while the rows are restored, so a comparison
// that the target judges more strictly than MySQL stops the restore on a row
// that MySQL accepted. Two such comparisons are found here, and the constraint
// is left out:
//
//   - =, <> and IN on a column with a case-insensitive collation, which both
//     targets compare case-sensitively;
//   - an ENUM or SET column compared with a number, which MySQL reads as the
//     index or the bits of the value, while the targets hold the label.
//
// Each comparison is judged by its own operands, so that the other parts of the
// expression do not decide it.

// checkComparison is one comparison of a CHECK constraint.
type checkComparison struct {
	left, right sigToks
	// equality is set for =, <>, IN and what compares the same way (NULLIF and
	// the simple form of CASE).
	equality bool
}

var numberTypes = setOf("tinyint", "smallint", "mediumint", "int", "bigint", "decimal", "numeric",
	"float", "double", "bit", "year")

// refusedComparison returns why the constraint cannot be output, or "". sig has
// passed the allow list of the views, and cols holds every column it names.
func refusedComparison(sig sigToks, cols map[string]source.ColumnDef, target string) string {
	comparisons := checkComparisons(sig)
	for _, c := range comparisons {
		for _, side := range [][2]sigToks{{c.left, c.right}, {c.right, c.left}} {
			for _, col := range operandColumns(side[0], cols) {
				if (col.DataType == "enum" || col.DataType == "set") && isNumberOperand(side[0], side[1], cols) {
					return "it compares the " + strings.ToUpper(col.DataType) + " column " + sqlvalue.QuoteIdent(col.Name) +
						" with a number, which MySQL reads as the index or the bits of the value and " + target +
						" compares with the label"
				}
			}
		}
	}
	for _, c := range comparisons {
		if !c.equality {
			continue
		}
		for _, side := range []sigToks{c.left, c.right} {
			for _, col := range operandColumns(side, cols) {
				if isCaseInsensitiveText(col) {
					return "it compares the column " + sqlvalue.QuoteIdent(col.Name) +
						", whose collation is case-insensitive, with =, <> or IN, which " + target + " does case-sensitively"
				}
			}
		}
	}
	return ""
}

// isCondition reports whether the operand is, as a whole, a condition such as
// (a = b) or (a IS NULL): its value is 1 or 0, not that of a column in it.
func isCondition(operand sigToks) bool {
	for len(operand) > 1 && operand.op(0, "(") && matchingParen(operand, 0) == len(operand)-1 {
		operand = operand[1 : len(operand)-1]
	}
	depth := 0
	for i := range operand {
		switch {
		case operand.op(i, "(") || operand.word(i, "case"):
			depth++
		case operand.op(i, ")") || operand.word(i, "end"):
			depth--
		case depth == 0:
			if operand.opIn(i, compareOps) {
				return true
			}
			for _, w := range []string{"and", "or", "is", "in", "between", "like"} {
				if operand.word(i, w) {
					return true
				}
			}
		}
	}
	return false
}

// operandColumns returns the columns whose value the operand holds. A condition
// holds none (its comparisons are judged on their own), and a column that is
// only tested by IS [NOT] NULL gives the operand no value of its own.
func operandColumns(operand sigToks, cols map[string]source.ColumnDef) []source.ColumnDef {
	if isCondition(operand) {
		return nil
	}
	var out []source.ColumnDef
	for i, t := range operand {
		if t.kind == tokIdent && !operand.word(i+1, "is") {
			out = append(out, cols[strings.ToLower(unquoteIdent(t.text))])
		}
	}
	return out
}

// isNumberOperand reports whether an ENUM or SET column in the operand own is
// compared as a number: own calculates with it, or other holds a number.
func isNumberOperand(own, other sigToks, cols map[string]source.ColumnDef) bool {
	for i := range own {
		// A sign has no operand before it.
		if own.opIn(i, numericOps) && i > 0 && !own.op(i-1, "(", ",") {
			return true
		}
	}
	return isNumberValue(other, cols)
}

// isNumberValue reports whether the value of the operand may be a number. A
// number that only selects or cuts a string does not make it one.
func isNumberValue(operand sigToks, cols map[string]source.ColumnDef) bool {
	// A condition is the number 1 or 0.
	if isCondition(operand) {
		return true
	}
	if branches, ok := stringBranches(operand, cols); ok {
		return slices.ContainsFunc(branches, func(b sigToks) bool { return isNumberValue(b, cols) })
	}
	for _, t := range operand {
		if t.kind == tokNumber {
			return true
		}
	}
	for _, col := range operandColumns(operand, cols) {
		if numberTypes[col.DataType] {
			return true
		}
	}
	return false
}

// stringFuncs return a string whatever their arguments are.
var stringFuncs = setOf("concat", "lower", "replace", "substr", "substring", "trim", "upper")

// stringBranches looks into an operand that is, as a whole, one call whose
// result is not made from all of its arguments: the two values of IF(), or none
// for a function that returns a string. A call that may use an ENUM or SET
// column as a number (the condition of IF(), the position of SUBSTR()) is not
// looked into.
func stringBranches(operand sigToks, cols map[string]source.ColumnDef) (branches []sigToks, ok bool) {
	for len(operand) > 1 && operand.op(0, "(") && matchingParen(operand, 0) == len(operand)-1 {
		operand = operand[1 : len(operand)-1]
	}
	if len(operand) < 3 || operand[0].kind != tokWord || !operand.op(1, "(") || matchingParen(operand, 1) != len(operand)-1 {
		return nil, false
	}
	name := strings.ToLower(operand[0].text)
	// decides holds the arguments that are not the result of the call.
	var decides sigToks
	switch {
	case name == "if":
		args := splitArgs(operand[2 : len(operand)-1])
		if len(args) != 3 {
			return nil, false
		}
		decides, branches = args[0], []sigToks{args[1], args[2]}
	case stringFuncs[name]:
		decides = operand
	default:
		return nil, false
	}
	for _, t := range decides {
		if t.kind != tokIdent {
			continue
		}
		if col := cols[strings.ToLower(unquoteIdent(t.text))]; col.DataType == "enum" || col.DataType == "set" {
			return nil, false
		}
	}
	return branches, true
}

// checkComparisons lists the comparisons of the expression.
func checkComparisons(sig sigToks) []checkComparison {
	var out []checkComparison
	for i := range sig {
		switch {
		case sig.opIn(i, compareOps):
			out = append(out, checkComparison{
				left:     operandBefore(sig, i),
				right:    sig[i+1 : operandEnd(sig, i+1)],
				equality: sig.op(i, "=", "<>", "!="),
			})
		case sig.word(i, "in"):
			if end := matchingParen(sig, i+1); end >= 0 {
				out = append(out, checkComparison{left: operandBefore(sig, i), right: sig[i+1 : end+1], equality: true})
			}
		case sig.word(i, "between"):
			// The value is compared with each bound, on either side of the AND.
			and := operandEnd(sig, i+1)
			if sig.word(and, "and") {
				value := operandBefore(sig, i)
				out = append(out, checkComparison{left: value, right: sig[i+1 : and]},
					checkComparison{left: value, right: sig[and+1 : operandEnd(sig, and+1)]})
			}
		case sig.word(i, "case") && !sig.word(i+1, "when"):
			out = append(out, caseComparison(sig, i))
		case sig.word(i, "nullif") && sig.op(i+1, "("):
			if end := matchingParen(sig, i+1); end >= 0 {
				if args := splitArgs(sig[i+2 : end]); len(args) == 2 {
					out = append(out, checkComparison{left: args[0], right: args[1], equality: true})
				}
			}
		}
	}
	return out
}

// isOperandBoundary reports whether sig[i] ends an operand when it is not
// inside parentheses or a CASE of the operand.
func isOperandBoundary(sig sigToks, i int) bool {
	if sig.op(i, ",") || sig.opIn(i, compareOps) {
		return true
	}
	for _, w := range []string{"and", "or", "when", "then", "else"} {
		if sig.word(i, w) {
			return true
		}
	}
	return false
}

// operandBefore returns the operand before the operator at sig[op]. The NOT of
// NOT IN and NOT BETWEEN is part of the operator.
func operandBefore(sig sigToks, op int) sigToks {
	end := op
	if sig.word(end-1, "not") {
		end--
	}
	depth := 0
	i := end - 1
	for ; i >= 0; i-- {
		switch {
		case sig.op(i, ")") || sig.word(i, "end"):
			depth++
		case sig.op(i, "(") || sig.word(i, "case"):
			if depth == 0 {
				return sig[i+1 : end]
			}
			depth--
		case depth == 0 && isOperandBoundary(sig, i):
			return sig[i+1 : end]
		}
	}
	return sig[:end]
}

// operandEnd returns the index after the operand that starts at sig[start].
func operandEnd(sig sigToks, start int) int {
	depth := 0
	for i := start; i < len(sig); i++ {
		switch {
		case sig.op(i, "(") || sig.word(i, "case"):
			depth++
		case sig.op(i, ")") || sig.word(i, "end"):
			if depth == 0 {
				return i
			}
			depth--
		case depth == 0 && isOperandBoundary(sig, i):
			return i
		}
	}
	return len(sig)
}

// caseComparison returns the comparison of "CASE x WHEN y THEN ...": x with
// each y.
func caseComparison(sig sigToks, at int) checkComparison {
	c := checkComparison{equality: true}
	first := operandEnd(sig, at+1)
	c.left = sig[at+1 : first]
	depth := 0
	for i := first; i < len(sig); i++ {
		switch {
		case sig.op(i, "(") || sig.word(i, "case"):
			depth++
		case sig.op(i, ")") || sig.word(i, "end"):
			if depth == 0 {
				return c
			}
			depth--
		case depth == 0 && sig.word(i, "when"):
			for j := i + 1; j < len(sig) && !sig.word(j, "then"); j++ {
				c.right = append(c.right, sig[j])
			}
		}
	}
	return c
}
