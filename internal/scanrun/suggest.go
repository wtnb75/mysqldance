package scanrun

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"mysqldance/internal/mask"
)

// The transforms a draft can choose, in the order that decides between them when
// several rules matched in one column: scan_replace, then hash_email, then
// hash_keep_shape (B-183).
const (
	kindNone = iota
	kindShape
	kindEmail
	kindScanReplace
)

// ruleKinds maps the id of a rule to the kind of transform the draft proposes. An
// id that is not here (a rule of the user, a standard gitleaks rule, and
// pii-column-birth, whose shape no transform keeps) gets a comment and no
// transform.
var ruleKinds = map[string]int{
	"pii-email": kindEmail, "pii-column-email": kindEmail,
	"pii-phone-jp": kindShape, "pii-phone-intl": kindShape, "pii-postal-jp": kindShape,
	"pii-credit-card": kindShape, "pii-my-number": kindShape, "pii-ipv4": kindShape, "pii-ipv6": kindShape,
	"pii-column-person-name": kindShape, "pii-column-phone": kindShape, "pii-column-address": kindShape,
	"pii-column-postal": kindShape, "pii-column-gov-id": kindShape, "pii-column-name-generic": kindShape,
	"pii-column-freetext": kindScanReplace,
}

// draftHeader opens every draft. It says what the draft is, so that nobody takes
// it for a finished rule file.
const draftHeader = `# A DRAFT of masking rules, written by "mysqldance scan --suggest".
# Check every rule before you use the file with --mask-rules.
# The findings are hints, not a guarantee: a column with no finding can still hold
# sensitive values, and a match can be a false positive. Each transform below is a
# first guess from the kind of rule that matched; change it to fit the column.
# A "#" line names a column that no transform was chosen for, and why.
version: 1
`

// Suggest writes a draft of a masking rule file (B-165) for the findings: a rule
// for each column or JSON path whose transform could be chosen from the rule that
// matched and passes the check of the rules against the catalog, and a comment for
// each one that could not. The transform depends on the rule only, so the same
// findings give the same bytes. It carries no value and no position of a row.
//
// existing are the rules of --mask-rules, when given: each candidate is checked
// together with them, as a dump would. A finding that is Masked (see Mark) is left
// out, and so is a column that has no finding.
//
// Every rule is checked together with the rules accepted before it, so the lines
// that are not comments load together. A rule that passes alone but conflicts with
// an earlier one (for example the two sides of a foreign key, where the first side
// fails alone) becomes a comment.
func Suggest(findings []Finding, cat mask.Catalog, existing *mask.Rules) ([]byte, error) {
	var base mask.Rules
	if existing != nil {
		base = *existing
	}
	base.Entries = slices.Clone(base.Entries)
	var open []Finding
	for _, f := range findings {
		if !f.Masked {
			open = append(open, f)
		}
	}
	sortFindings(open)

	var body bytes.Buffer
	var accepted []mask.Entry
	for i := 0; i < len(open); {
		j := i
		for j < len(open) && sameColumn(open[i], open[j]) {
			j++
		}
		d := &drafter{cat: cat, base: base, prior: accepted, body: &body}
		d.column(open[i:j])
		accepted = append(accepted, d.accepted...)
		i = j
	}

	var out bytes.Buffer
	out.WriteString(draftHeader)
	if len(accepted) == 0 {
		out.WriteString("rules: {}\n")
	} else {
		out.WriteString("rules:\n")
	}
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func sameColumn(a, b Finding) bool {
	return a.DB == b.DB && a.Table == b.Table && a.Column == b.Column
}

// drafter drafts the rules of one column.
type drafter struct {
	cat      mask.Catalog
	base     mask.Rules
	prior    []mask.Entry // rules accepted for the columns before this one
	body     *bytes.Buffer
	accepted []mask.Entry
}

// column drafts one column from its findings (sorted by path, then rule).
func (d *drafter) column(fs []Finding) {
	key := mask.Key{DB: fs[0].DB, Table: fs[0].Table, Column: fs[0].Column}
	if k, err := mask.SplitKey(key.String()); err != nil || k != key {
		// A name with a dot in the database or the column cannot be written as DB.TABLE.COLUMN.
		d.comment(key.String(), "the name cannot be written as DB.TABLE.COLUMN in a rule file; write the rule by hand")
		return
	}
	if !utf8.ValidString(key.String()) {
		d.comment(key.String(), "the name is not valid UTF-8 and cannot be written in a rule file; write the rule by hand")
		return
	}
	if d.isJSON(key) {
		d.jsonColumn(key, fs)
		return
	}
	kind := kindNone
	for _, f := range fs {
		kind = max(kind, ruleKinds[f.Rule])
	}
	if kind == kindNone {
		d.unmapped(key.String(), "", fs, "was found; choose a transform", true)
		return
	}
	rule := ruleOf(kind)
	if err := d.check(key, rule); err != nil {
		d.comment(key.String(), reason(err))
		return
	}
	d.accept(key, rule)
	d.writeKey(key.String())
	d.writeRule("  ", rule)
	d.unmapped(key.String(), "", fs, "was also found; the transform above may not cover it", false)
}

// jsonColumn drafts a JSON column: one rule per path. hash_email and scan_replace
// do not work below a path, so an e-mail address becomes hash_keep_shape and free
// text is left to the user. A finding of the whole value (no path) or beyond the
// limit of paths is a comment: it needs a decision about the whole column.
func (d *drafter) jsonColumn(key mask.Key, fs []Finding) {
	name := key.String()
	byPath := map[string][]Finding{}
	var paths []string
	for _, f := range fs {
		if _, ok := byPath[f.Path]; !ok {
			paths = append(paths, f.Path)
		}
		byPath[f.Path] = append(byPath[f.Path], f)
	}
	var chosen []mask.PathRule
	var lines bytes.Buffer
	for _, p := range paths {
		pf := byPath[p]
		if p == "" || p == overPath {
			d.unmapped(name, "", pf, "was found in the whole value or in more than "+strconv.Itoa(maxPaths)+" paths; decide for the whole column", true)
			continue
		}
		kind := kindNone
		for _, f := range pf {
			kind = max(kind, ruleKinds[f.Rule])
		}
		switch kind {
		case kindNone:
			d.unmapped(name, p, pf, "was found; choose a transform", true)
			continue
		case kindScanReplace:
			d.unmapped(name, p, pf, "was found; scan_replace cannot be used on a JSON path, choose a transform", true)
			continue
		}
		rule := mask.Rule{Use: "hash_keep_shape"}
		try := append(slices.Clone(chosen), mask.PathRule{Path: p, Rule: rule})
		if err := d.check(key, mask.Rule{Paths: try}); err != nil {
			d.comment(name+" "+commentText(p), reason(err))
			continue
		}
		chosen = try
		fmt.Fprintf(&lines, "      %s:\n        use: %s\n", yamlQuote(p), rule.Use)
	}
	if len(chosen) == 0 {
		return
	}
	d.accept(key, mask.Rule{Paths: chosen})
	d.writeKey(name)
	d.body.WriteString("    paths:\n")
	d.body.Write(lines.Bytes())
}

// isJSON reports whether the catalog lists the column as JSON.
func (d *drafter) isJSON(k mask.Key) bool {
	for _, t := range d.cat.Databases[k.DB] {
		if t.Name != k.Table {
			continue
		}
		for _, c := range t.Columns {
			if c.Name == k.Column {
				return strings.EqualFold(c.TypeName, "JSON")
			}
		}
	}
	return false
}

func ruleOf(kind int) mask.Rule {
	switch kind {
	case kindScanReplace:
		return mask.Rule{Use: "scan_replace", Args: map[string]any{"builtin": []string{"pii"}}}
	case kindEmail:
		return mask.Rule{Use: "hash_email"}
	}
	return mask.Rule{Use: "hash_keep_shape"}
}

// check validates the rule for one column together with the rules of the user, as
// a dump would (Rules.Resolve, with an empty salt as Rules.Coverage does).
func (d *drafter) check(key mask.Key, rule mask.Rule) error {
	rules := d.base
	rules.Entries = append(slices.Clone(d.base.Entries), d.prior...)
	rules.Entries = append(rules.Entries, d.accepted...)
	rules.Entries = append(rules.Entries, mask.Entry{Spec: key.String(), Key: key, Rule: rule})
	_, err := rules.Resolve(d.cat, mask.DefaultRegistry(), &mask.Salt{})
	return err
}

func (d *drafter) accept(key mask.Key, rule mask.Rule) {
	d.accepted = append(d.accepted, mask.Entry{Spec: key.String(), Key: key, Rule: rule})
}

func (d *drafter) writeKey(name string) {
	d.body.WriteString("  " + yamlQuote(name) + ":\n")
}

func (d *drafter) writeRule(indent string, r mask.Rule) {
	d.body.WriteString(indent + "  use: " + r.Use + "\n")
	if r.Use == "scan_replace" {
		d.body.WriteString(indent + "  builtin: [pii]\n")
	}
}

// comment writes "# NAME: TEXT". The text is one line.
func (d *drafter) comment(name, text string) {
	d.body.WriteString("  # " + commentText(name) + ": " + commentText(text) + "\n")
}

// unmapped writes a comment for each distinct rule of fs (only those that have no
// transform of their own, unless includeMapped): with a path, "DB.TABLE.COLUMN PATH: RULE what".
func (d *drafter) unmapped(name, path string, fs []Finding, what string, includeMapped bool) {
	seen := map[string]bool{}
	if path != "" {
		name += " " + path
	}
	for _, f := range fs {
		if !includeMapped && ruleKinds[f.Rule] != kindNone {
			continue
		}
		if seen[f.Rule] {
			continue
		}
		seen[f.Rule] = true
		d.comment(name, f.Rule+" "+what)
	}
}

var reasonPrefix = regexp.MustCompile(`^rule .*? \(line \d+\): `)

// reason is the first problem of a failed check, without the name of the rule.
func reason(err error) string {
	first, _, _ := strings.Cut(err.Error(), "\n")
	return reasonPrefix.ReplaceAllString(first, "")
}

// commentText makes s fit on one comment line: a control character becomes "?".
func commentText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 {
			return '?'
		}
		return r
	}, s)
}

// yamlQuote writes s as a double-quoted YAML scalar. Go's quoting uses only
// escapes that YAML knows; a name that is not valid UTF-8 is never quoted (the
// callers write a comment for it), because \xNN would mean a code point in YAML.
func yamlQuote(s string) string { return strconv.Quote(s) }

// WriteSuggestFile writes the draft to a new file; an existing file is an error
// and is never overwritten. A file that could not be written completely is removed.
func WriteSuggestFile(path string, draft []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s already exists; it is not overwritten", path)
		}
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	_, err = io.Copy(f, bytes.NewReader(draft))
	return err
}
