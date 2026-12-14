package writer

import (
	"bytes"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
)

// The mysql client command \C that starts every MySQL file is not SQL for
// SQLite or PostgreSQL: those targets must not carry it.
func TestNonMySQLTargetsHaveNoClientCommand(t *testing.T) {
	sqlite := NewSQLite(datafile.Options{})
	pg := NewPostgres(datafile.Options{})
	sqliteSchema := typesSchema()
	pgSchema := crossDBSchema("d", "b")
	cases := []struct {
		name   string
		w      Writer
		schema Schema
		table  int
	}{
		{"sqlite", sqlite, sqliteSchema, 0},
		{"postgres", pg, pgSchema, 1},
	}
	for _, c := range cases {
		var b bytes.Buffer
		if err := c.w.WriteSchema(&b, c.schema); err != nil {
			t.Fatal(err)
		}
		texts := []string{b.String()}
		info := c.schema.Tables[c.table]
		if def, ok := c.schema.Defs[info.Name]; ok && info.Def == nil {
			info.Def = &def
		}
		texts = append(texts, renderParts(t, dataParts(c.w, c.schema.DB, info, nil))...)
		for _, text := range texts {
			if strings.Contains(text, "\\C ") || strings.Contains(text, "utf8mb4") {
				t.Errorf("%s output has the MySQL client line:\n%s", c.name, text)
			}
		}
	}
}
