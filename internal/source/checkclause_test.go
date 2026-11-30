package source

import "testing"

// MySQL returns CHECK_CLAUSE with the text escaped once more: every quote is
// \' and every backslash is \\ (observed on MySQL 8.0; the literals below are
// what information_schema holds, not what the mysql client prints).
func TestUnescapeCheckClause(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"nothing to undo", "(`a` > 0)", "(`a` > 0)"},
		{"a quoted literal", `(` + "`name`" + ` <> _utf8mb4\'bad\')`, `(` + "`name`" + ` <> _utf8mb4'bad')`},
		// The literal 'it\'s' (MySQL's own escape inside the string) is escaped again.
		{"a quote inside a literal", `_utf8mb4\'it\\\'s\'`, `_utf8mb4'it\'s'`},
		{"a backslash inside a literal", `_utf8mb4\'a\\\\b\'`, `_utf8mb4'a\\b'`},
		{"a double quote is not escaped", `_utf8mb4\'q"x\'`, `_utf8mb4'q"x'`},
		{"a lone trailing backslash is kept", `x\`, `x\`},
		// A server that does not escape has a quote with no backslash before it
		// (the one that opens a literal); its backslashes are the literal's own.
		{"a clause that is not escaped is kept", `(` + "`c`" + ` <> 'a\\b')`, `(` + "`c`" + ` <> 'a\\b')`},
		{"a clause that is not escaped, with an escaped quote", `_utf8mb4'it\'s'`, `_utf8mb4'it\'s'`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := unescapeCheckClause(c.in); got != c.want {
				t.Errorf("unescapeCheckClause(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
