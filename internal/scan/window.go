package scan

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// componentWindow is the parsed `within` value of a betterleaks component. It
// uses the same directional line/column grammar as betterleaks' context window
// (spec 20.8.1): tokens like `5L`, `-2C`, `+4C`, separated by commas.
type componentWindow struct {
	mode        windowMode
	colsBefore  int
	colsAfter   int
	linesBefore int
	linesAfter  int
}

type windowMode int

const (
	windowNone windowMode = iota
	windowCols
	windowBox
)

func (w componentWindow) isZero() bool { return w.mode == windowNone }

var windowTokenRE = regexp.MustCompile(`(?i)^([+-]?)(\d+)([CL]?)$`)

type windowDirection struct {
	before     int
	after      int
	bidirected int
}

func (d *windowDirection) apply(marker string, amount int) {
	switch marker {
	case "-":
		d.before = max(d.before, amount)
	case "+":
		d.after = max(d.after, amount)
	default:
		d.bidirected = max(d.bidirected, amount)
	}
}

func parseComponentWindow(value string) (componentWindow, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "0" {
		return componentWindow{}, nil
	}
	var cols, lines windowDirection
	hasLines, hasCols := false, false
	for token := range strings.SplitSeq(value, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			return componentWindow{}, fmt.Errorf("empty token in component within %q", value)
		}
		m := windowTokenRE.FindStringSubmatch(token)
		if m == nil {
			return componentWindow{}, fmt.Errorf("invalid component within token %q", token)
		}
		amount, err := strconv.Atoi(m[2])
		if err != nil {
			return componentWindow{}, fmt.Errorf("invalid component within amount %q: %w", m[2], err)
		}
		unit := strings.ToUpper(m[3])
		if unit == "" {
			unit = "C"
		}
		switch unit {
		case "L":
			hasLines = true
			amount = max(amount-1, 0)
			lines.apply(m[1], amount)
		case "C":
			hasCols = true
			cols.apply(m[1], amount)
		default:
			return componentWindow{}, fmt.Errorf("invalid component within unit %q", unit)
		}
	}
	w := componentWindow{
		colsBefore: max(cols.before, cols.bidirected),
		colsAfter:  max(cols.after, cols.bidirected),
	}
	switch {
	case hasLines:
		w.mode = windowBox
		w.linesBefore = max(lines.before, lines.bidirected)
		w.linesAfter = max(lines.after, lines.bidirected)
	case hasCols:
		w.mode = windowCols
	default:
		return componentWindow{}, fmt.Errorf("invalid component within %q", value)
	}
	return w, nil
}

// matchLoc is a full match location, as betterleaks computes it: lines are
// 1-based, the start column is 1-based, and the end column is the byte offset
// of the end within its line (so the end position is exclusive).
type matchLoc struct {
	startLine int
	startCol  int
	endLine   int
	endCol    int
}

// appendLineOffsets returns the byte offset of the start of each line of s.
// Lines are split at "\n" only; there is no entry for the empty line after a
// trailing newline, as in betterleaks.
func appendLineOffsets(s string) []int {
	out := []int{0}
	off := 0
	for off < len(s) {
		i := strings.IndexByte(s[off:], '\n')
		if i < 0 {
			break
		}
		off += i + 1
		if off == len(s) {
			break
		}
		out = append(out, off)
	}
	return out
}

func offsetToLineNumber(offsets []int, offset int) int {
	index, found := slices.BinarySearch(offsets, offset)
	if found || index == 0 {
		return index + 1
	}
	return index
}

func locationAt(offsets []int, start, end int) matchLoc {
	startLine := offsetToLineNumber(offsets, start)
	endLine := offsetToLineNumber(offsets, end)
	return matchLoc{
		startLine: startLine,
		startCol:  start - offsets[startLine-1] + 1,
		endLine:   endLine,
		endCol:    end - offsets[endLine-1],
	}
}

func locOverlap(a, b matchLoc) bool {
	return a.startLine > 0 && b.startLine > 0 &&
		(a.startLine < b.endLine || a.startLine == b.endLine && a.startCol <= b.endCol) &&
		(b.startLine < a.endLine || b.startLine == a.endLine && b.startCol <= a.endCol)
}

func findingStartOffset(offsets []int, loc matchLoc) (int, bool) {
	line := loc.startLine - 1
	if line < 0 || line >= len(offsets) || loc.startCol < 1 {
		return 0, false
	}
	return offsets[line] + loc.startCol - 1, true
}

func findingEndOffset(offsets []int, loc matchLoc) (int, bool) {
	line := loc.endLine - 1
	if line < 0 || line >= len(offsets) || loc.endCol < 0 {
		return 0, false
	}
	return offsets[line] + loc.endCol, true
}

// withinComponent reports whether component is within the window around
// primary, as betterleaks' withinProximity does.
func withinComponent(offsets []int, raw string, primary, component matchLoc, w componentWindow) bool {
	if w.isZero() {
		return true
	}
	switch w.mode {
	case windowCols:
		primaryStart, ok := findingStartOffset(offsets, primary)
		if !ok {
			return false
		}
		primaryEnd, ok := findingEndOffset(offsets, primary)
		if !ok {
			return false
		}
		componentStart, ok := findingStartOffset(offsets, component)
		if !ok {
			return false
		}
		return componentStart >= max(primaryStart-w.colsBefore, 0) &&
			componentStart < min(primaryEnd+w.colsAfter, len(raw))
	case windowBox:
		if component.startLine < primary.startLine-w.linesBefore ||
			component.startLine > primary.endLine+w.linesAfter {
			return false
		}
		if primary.startLine == primary.endLine && (w.colsBefore > 0 || w.colsAfter > 0) {
			componentColumn := component.startCol - 1
			windowStart := max(primary.startCol-1-w.colsBefore, 0)
			windowEnd := primary.endCol + w.colsAfter
			return componentColumn >= windowStart && componentColumn < windowEnd
		}
		return true
	default:
		return false
	}
}
