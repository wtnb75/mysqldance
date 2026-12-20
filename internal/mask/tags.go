package mask

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// TagPrefix starts a masking tag in a column COMMENT (B-194): @mask:NAME, or
// @mask:NAME(arg=value, ...).
const TagPrefix = "@mask:"

// ColumnTag is a column and its COMMENT, for a column whose COMMENT holds
// TagPrefix. The source reads them (Snapshot.MaskTags).
type ColumnTag struct {
	DB, Table, Column, Comment string
}

// tagReserved are the keys of a rule that a tag cannot set: they need more than
// a name and arguments (paths), or are not supported (when, on_null,
// on_collision), or mark scan-k (quasi).
var tagReserved = map[string]bool{"when": true, "on_null": true, "on_collision": true, "paths": true, "quasi": true, "checked": true}

// tagError is the error of a tag that cannot be read. Its text is a fixed
// reason: a COMMENT is never echoed, since it may hold a secret that was written
// there by mistake (and the schema file keeps it, but a log is read elsewhere).
type tagError string

func (e tagError) Error() string { return string(e) }

// ParseTag reads the tag of a column COMMENT. The text before and after the tag
// is ignored. found is false when the COMMENT has no tag. The rule is built with
// the same checks as a rule of the rules file; raw is the text of the tag.
func ParseTag(comment string, reg *Registry) (rule Rule, raw string, found bool, err error) {
	_, after, ok := strings.Cut(comment, TagPrefix)
	if !ok {
		return Rule{}, "", false, nil
	}
	rest := after
	if strings.Contains(rest, TagPrefix) {
		return Rule{}, "", true, tagError("more than one @mask tag in the COMMENT")
	}
	n := 0
	for n < len(rest) && (rest[n] == '_' || rest[n] >= '0' && rest[n] <= '9' || rest[n] >= 'a' && rest[n] <= 'z' || rest[n] >= 'A' && rest[n] <= 'Z') {
		n++
	}
	name := rest[:n]
	if name == "" {
		return Rule{}, "", true, tagError("the @mask tag has no transform name")
	}
	if _, ok := reg.Lookup(name); !ok {
		return Rule{}, "", true, tagError("the @mask tag names an unknown transform")
	}
	raw = TagPrefix + name
	var args []string
	if n < len(rest) && rest[n] == '(' {
		end, parts, ok := splitTagArgs(rest[n+1:])
		if !ok {
			return Rule{}, "", true, tagError("the @mask tag has an unclosed or malformed argument list")
		}
		args = parts
		raw = TagPrefix + rest[:n+1+end+1]
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	add := func(k string, v *yaml.Node) {
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, v)
	}
	add("use", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name})
	seen := map[string]bool{"use": true}
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return Rule{}, "", true, tagError("an argument of the @mask tag is not of the form name=value")
		}
		if tagReserved[k] {
			return Rule{}, "", true, tagError("the @mask tag sets a key that a tag cannot set (paths, when, on_null, on_collision, quasi, checked need the rules file)")
		}
		if k == "config" && name == "scan_replace" {
			// A COMMENT is written by whoever can alter the table, not by the one who
			// runs the dump: it must not make the dump read a file of this machine.
			return Rule{}, "", true, tagError("the @mask tag names a file, which only the rules file may do")
		}
		if seen[k] {
			return Rule{}, "", true, tagError("the @mask tag repeats an argument")
		}
		seen[k] = true
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(strings.TrimSpace(v)), &doc); err != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
			return Rule{}, "", true, tagError("an argument value of the @mask tag is not a YAML value")
		}
		add(k, doc.Content[0])
	}
	p := &parser{reg: reg}
	rule = p.parseRule(node, "tag", false)
	if len(p.errs) > 0 {
		return Rule{}, "", true, tagError("the @mask tag has an argument that the transform does not take, a value of the wrong kind, or lacks a required argument (the arguments are those of the rules file)")
	}
	return rule, raw, true, nil
}

// splitTagArgs reads the argument list after the opening parenthesis: it
// returns the offset of the closing one and the arguments split at the commas
// that are outside brackets and quotes. ok is false when no parenthesis closes.
func splitTagArgs(s string) (end int, parts []string, ok bool) {
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		case c == ',' && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		case c == ')' && depth == 0:
			if last := strings.TrimSpace(s[start:i]); last != "" || len(parts) > 0 {
				parts = append(parts, s[start:i])
			}
			return i, parts, true
		}
	}
	return 0, nil, false
}

// WithTags returns the rules to dump with when tags are read from column
// COMMENTs (B-194): the rules of the file (nil for none), plus one rule for
// each tagged column. The rules file wins: a column that it has a rule for keeps
// that rule, and the tag is ignored with an Info log (a rule that only marks the
// column quasi is no rule here, and takes the transform of the tag). A column of
// a table that has no rows in the output (a view, an excluded table) is
// skipped. Every tag that cannot be read is reported (joined), naming the
// column and never the COMMENT. rules is not changed.
func WithTags(rules *Rules, tags []ColumnTag, cat Catalog, reg *Registry, log *slog.Logger) (*Rules, error) {
	out := &Rules{}
	if rules != nil {
		*out = *rules
		out.Entries = append([]Entry(nil), rules.Entries...)
	}
	byColumn := map[string]int{} // normalized key -> index in out.Entries
	for i, e := range out.Entries {
		if e.Key.Column == Wildcard {
			continue
		}
		if dbName, tbl, err := cat.lookupTable(e.Key); err == nil {
			byColumn[cat.normKey(dbName, tbl.Name, e.Key.Column)] = i
		}
	}
	var errs []error
	var used []string
	for _, t := range tags {
		key := Key{DB: t.DB, Table: t.Table, Column: t.Column}
		dbName, tbl, err := cat.lookupTable(key)
		if err != nil {
			continue // not dumped, or no rows in the output
		}
		norm := cat.normKey(dbName, tbl.Name, t.Column)
		i, inFile := byColumn[norm]
		// The tag is read first: one that cannot be read stops the run even where
		// the rules file wins.
		rule, raw, found, err := ParseTag(t.Comment, reg)
		if !found {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("column %s: %w", key, err))
			continue
		}
		if inFile && (out.Entries[i].Rule.Use != "" || len(out.Entries[i].Rule.Paths) > 0) {
			log.Info("mask tag ignored: the rules file has a rule for the column", "column", key.String())
			continue
		}
		used = append(used, key.String()+"\x00"+raw)
		if inFile {
			// Only quasi in the file: the tag gives the transform.
			e := &out.Entries[i]
			e.Rule.Use, e.Rule.Args, e.Rule.Domain = rule.Use, rule.Args, rule.Domain
			continue
		}
		out.Entries = append(out.Entries, Entry{Spec: key.String(), Key: key, Rule: rule, Tag: true})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if len(used) > 0 {
		// The hash in every file says which rules masked it, so a tag counts.
		// The order of tags follows the table-name collation of the server, so the
		// hash is made from the sorted list (determinism).
		sort.Strings(used)
		h := sha256.New()
		h.Write([]byte(out.Hash))
		for _, u := range used {
			h.Write([]byte("\n" + u))
		}
		out.Hash = hex.EncodeToString(h.Sum(nil)[:8])
		log.Info("mask rules read from column comments", "columns", len(used))
	}
	return out, nil
}
