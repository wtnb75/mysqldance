package dumpread

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"mysqldance/internal/mask"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// column is one column of a CREATE TABLE of the dump.
type column struct {
	cat       mask.CatalogColumn
	invisible bool
}

// table is one table of the dump: its columns, as the schema file defines them,
// and the data files that hold its rows.
type table struct {
	name    string
	columns []column
	files   []string // paths, in file name order
}

// info returns what the scan needs of the table: the columns that a SELECT of the
// server returns (every column but the generated ones, invisible ones included).
func (t *table) info() source.TableInfo {
	ti := source.TableInfo{Name: t.name}
	for _, c := range t.columns {
		if !c.cat.Generated {
			ti.Columns = append(ti.Columns, sqlvalue.Column{Name: c.cat.Name, TypeName: c.cat.TypeName})
		}
	}
	return ti
}

// implicitColumns are the columns an INSERT without a column list fills: the
// server leaves out the generated and the invisible ones.
func (t *table) implicitColumns() []string {
	var out []string
	for _, c := range t.columns {
		if !c.cat.Generated && !c.invisible {
			out = append(out, c.cat.Name)
		}
	}
	return out
}

func (t *table) column(name string) (column, bool) {
	for _, c := range t.columns {
		if c.cat.Name == name {
			return c, true
		}
	}
	return column{}, false
}

// parseSchema reads the schema file of one database: the name of the database
// (its USE statement) and its CREATE TABLE statements. It reads only what the
// schema file of mysqldance holds: lines of the header, DROP TABLE and CREATE
// TABLE statements.
func parseSchema(text string) (db string, tables []*table, err error) {
	seen := map[string]bool{}
	for pos := 0; pos < len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		var line string
		if end < 0 {
			line, end = text[pos:], len(text)
		} else {
			line, end = text[pos:pos+end], pos+end+1
		}
		switch {
		case strings.HasPrefix(line, "USE "):
			name, rest, ok := parseIdent(line[len("USE "):])
			if !ok || rest != ";" {
				return "", nil, errors.New("cannot read a USE statement")
			}
			db = name
			pos = end
		case strings.HasPrefix(line, "CREATE TABLE "):
			stop, err := statementEnd(text, pos)
			if err != nil {
				return "", nil, err
			}
			t, err := parseCreate(text[pos:stop])
			if err != nil {
				return "", nil, err
			}
			if seen[t.name] {
				return "", nil, errors.New("a table is defined twice")
			}
			seen[t.name] = true
			tables = append(tables, t)
			pos = stop + 1
		default:
			pos = end
		}
	}
	if db == "" {
		return "", nil, errors.New("no USE statement")
	}
	return db, tables, nil
}

// statementEnd returns the index of the ";" that ends the statement starting at
// text[start], skipping quoted names and strings.
func statementEnd(text string, start int) (int, error) {
	for i := start; i < len(text); i++ {
		switch text[i] {
		case ';':
			return i, nil
		case '`', '\'', '"':
			j := skipQuoted(text, i)
			if j < 0 {
				return 0, errors.New("a CREATE TABLE statement is not terminated")
			}
			i = j
		}
	}
	return 0, errors.New("a CREATE TABLE statement is not terminated")
}

// skipQuoted returns the index of the quote that closes the token starting at
// s[i], or -1. A doubled quote continues the token; in a string a backslash
// escapes the next byte.
func skipQuoted(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			if q != '`' {
				j++
			}
		case q:
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j
		}
	}
	return -1
}

// parseIdent reads a backtick-quoted name at the start of s and returns it with
// the rest of s.
func parseIdent(s string) (name, rest string, ok bool) {
	if s == "" || s[0] != '`' {
		return "", "", false
	}
	end := skipQuoted(s, 0)
	if end < 0 {
		return "", "", false
	}
	return strings.ReplaceAll(s[1:end], "``", "`"), s[end+1:], true
}

var tableCharset = regexp.MustCompile(`(?i)(?:CHARSET|CHARACTER SET)=(\w+)`)

// parseCreate reads one CREATE TABLE statement (without its semicolon).
func parseCreate(stmt string) (*table, error) {
	name, _, ok := parseIdent(strings.TrimPrefix(stmt, "CREATE TABLE "))
	if !ok {
		return nil, errors.New("cannot read the name of a CREATE TABLE statement")
	}
	items, options, err := schemafile.Definition(stmt)
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", name, err)
	}
	if q := strings.IndexByte(options, '\''); q >= 0 {
		options = options[:q]
	}
	charset := ""
	if m := tableCharset.FindStringSubmatch(options); m != nil {
		charset = strings.ToLower(m[1])
	}
	t := &table{name: name}
	for _, item := range items {
		item = strings.TrimLeft(item, " \t\n")
		if !strings.HasPrefix(item, "`") {
			continue // a key or a constraint
		}
		c, err := parseColumn(item, charset)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", name, err)
		}
		t.columns = append(t.columns, c)
	}
	if len(t.columns) == 0 {
		return nil, fmt.Errorf("table %s: no columns", name)
	}
	return t, nil
}

// stopWords end the type of a column definition.
var stopWords = map[string]bool{
	"NOT": true, "NULL": true, "DEFAULT": true, "CHARACTER": true, "CHARSET": true, "COLLATE": true,
	"GENERATED": true, "AS": true, "AUTO_INCREMENT": true, "COMMENT": true, "ON": true,
	"VISIBLE": true, "INVISIBLE": true, "UNIQUE": true, "PRIMARY": true, "KEY": true, "SRID": true,
	"STORED": true, "VIRTUAL": true, "COLUMN_FORMAT": true, "STORAGE": true, "REFERENCES": true,
	"CHECK": true, "CONSTRAINT": true,
}

var textTypes = map[string]bool{
	"char": true, "varchar": true, "tinytext": true, "text": true, "mediumtext": true,
	"longtext": true, "enum": true, "set": true,
}

type word struct {
	w   string // upper case
	pos int
}

// parseColumn reads one column definition: `name` type attributes. It reads the
// attributes that the scan and the check of masking rules need, and nothing else.
func parseColumn(item, tableCharset string) (column, error) {
	name, rest, ok := parseIdent(item)
	if !ok {
		return column{}, errors.New("cannot read the name of a column")
	}
	var words []word
	invisible := false
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == '`' || c == '\'' || c == '"':
			j := skipQuoted(rest, i)
			if j < 0 {
				return column{}, fmt.Errorf("column %s: a quoted token is not terminated", name)
			}
			i = j
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '/' && i+1 < len(rest) && rest[i+1] == '*':
			end := strings.Index(rest[i:], "*/")
			if end < 0 {
				return column{}, fmt.Errorf("column %s: a comment is not terminated", name)
			}
			if depth == 0 {
				if strings.Contains(strings.ToUpper(rest[i:i+end]), "INVISIBLE") {
					invisible = true
				}
				words = append(words, word{w: "/*", pos: i})
			}
			i += end + 1
		case depth == 0 && isWordByte(c):
			j := i
			for j < len(rest) && isWordByte(rest[j]) {
				j++
			}
			words = append(words, word{w: strings.ToUpper(rest[i:j]), pos: i})
			i = j - 1
		}
	}
	if len(words) == 0 {
		return column{}, fmt.Errorf("column %s has no type", name)
	}
	typeEnd := len(rest)
	for _, w := range words {
		if stopWords[w.w] || w.w == "/*" {
			typeEnd = w.pos
			break
		}
	}
	colType := strings.TrimSpace(rest[:typeEnd])
	dataType := strings.ToLower(strings.TrimSpace(strings.SplitN(colType, "(", 2)[0]))
	if i := strings.IndexByte(dataType, ' '); i >= 0 {
		dataType = dataType[:i]
	}
	if dataType == "" {
		return column{}, fmt.Errorf("column %s has no type", name)
	}
	cc := mask.CatalogColumn{
		Name: name, ColumnType: strings.ToLower(colType), DataType: dataType,
		TypeName: source.CatalogTypeName(dataType, strings.ToLower(colType)), Nullable: true,
	}
	for i, w := range words {
		next := ""
		if i+1 < len(words) {
			next = words[i+1].w
		}
		switch w.w {
		case "GENERATED", "AS":
			cc.Generated = true
		case "INVISIBLE":
			invisible = true
		case "NOT":
			if next == "NULL" {
				cc.Nullable = false
			}
		case "CHARSET":
			cc.CharacterSet = strings.ToLower(next)
		case "CHARACTER":
			if next == "SET" && i+2 < len(words) {
				cc.CharacterSet = strings.ToLower(words[i+2].w)
			}
		}
	}
	if cc.CharacterSet == "" && textTypes[dataType] {
		cc.CharacterSet = tableCharset
	}
	return column{cat: cc, invisible: invisible}, nil
}

func isWordByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}
