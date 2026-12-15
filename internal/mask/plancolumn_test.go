package mask

import (
	"strings"
	"testing"

	"mysqldance/internal/sqlvalue"
)

func shapeColumns() []sqlvalue.Column {
	var cols []sqlvalue.Column
	for _, c := range shapeCatalog().Databases["shop"][0].Columns {
		cols = append(cols, sqlvalue.Column{Name: c.Name, TypeName: c.TypeName, CharacterSet: c.CharacterSet})
	}
	return cols
}

// The function of Plan.Column gives the value that Plan.Table writes for the
// same cell (B-200), and an error never holds the value.
func TestPlanColumnMatchesTable(t *testing.T) {
	plan, err := resolveRules(t, shapeCatalog(), shapeRules("v"), shapeSaltOf(t, "0123456789abcdef-salt"))
	if err != nil {
		t.Fatal(err)
	}
	cols := shapeColumns()
	one, err := plan.Column("shop", "users", cols, "V")
	if err != nil {
		t.Fatal(err)
	}
	whole, err := plan.Table("shop", "users", cols)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"alice@example.com", "", "Tokyo 123"} {
		got, err := one(sqlvalue.NewValue("VARCHAR", []byte(in), false))
		if err != nil {
			t.Fatal(err)
		}
		row := make([]sqlvalue.Value, len(cols))
		for i, c := range cols {
			row[i] = sqlvalue.NewValue(c.TypeName, []byte("0"), false)
		}
		row[1] = sqlvalue.NewValue("VARCHAR", []byte(in), false)
		if err := whole(row); err != nil {
			t.Fatal(err)
		}
		if got.Literal() != row[1].Literal() {
			t.Errorf("Column(%q) = %s, Table = %s", in, got.Literal(), row[1].Literal())
		}
	}
	// NULL stays NULL.
	if got, err := one(sqlvalue.NewValue("VARCHAR", nil, true)); err != nil || !got.IsNull() {
		t.Errorf("NULL: %v, %v", got, err)
	}
}

func TestPlanColumnRefusals(t *testing.T) {
	plan, err := resolveRules(t, shapeCatalog(), shapeRules("v"), shapeSaltOf(t, "0123456789abcdef-salt"))
	if err != nil {
		t.Fatal(err)
	}
	cols := shapeColumns()
	for name, c := range map[string]string{"no rule": "w", "no such column": "nope"} {
		if _, err := plan.Column("shop", "users", cols, c); err == nil || !strings.Contains(err.Error(), "no masking rule") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := plan.Column("shop", "users", cols[:1], "v"); err == nil {
		t.Error("columns that moved: no error")
	}
	var nilPlan *Plan
	if _, err := nilPlan.Column("shop", "users", cols, "v"); err == nil {
		t.Error("nil plan: no error")
	}
}
