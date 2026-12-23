package source

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestDefs(t *testing.T) {
	cfg, db, conn := testDB(t)
	// MariaDB and MySQL 5.7 (and 5.6 and 5.5; mysql57 below covers all) have no
	// functional key parts. 5.7 also drops DESC of a key part and parses a CHECK
	// without keeping it.
	functionalKey, wantFunctional := " KEY ((qty + 1)),", 1
	mariadb, mysql57 := isMariaDB(t, conn), isMySQL5(t, conn)
	// MySQL 5.5 has a CURRENT_TIMESTAMP default for TIMESTAMP only, and no
	// FULLTEXT index on InnoDB.
	mysql55 := isMySQL55(t, conn)
	createdType, fulltextKey := "DATETIME", " FULLTEXT KEY ft_note (note),"
	if mysql55 {
		createdType, fulltextKey = "TIMESTAMP", ""
	}
	// MySQL 5.5 and 5.6 have no generated columns: twice is a plain column there.
	twiceDef, wantGenerated := "INT AS (parent_id * 2) VIRTUAL", true
	if isMySQLBefore57(t, conn) {
		twiceDef, wantGenerated = "INT", false
	}
	if mariadb || mysql57 {
		functionalKey, wantFunctional = "", 0
	}
	mustExec(t, conn,
		"CREATE TABLE parent (id BIGINT UNSIGNED NOT NULL PRIMARY KEY, code VARCHAR(10) NOT NULL, UNIQUE KEY uk_code (code), UNIQUE KEY uk_id_code (id, code))",
		"CREATE TABLE child ("+
			" id INT NOT NULL AUTO_INCREMENT,"+
			" parent_id BIGINT UNSIGNED NULL,"+
			" code VARCHAR(10) NOT NULL DEFAULT 'x',"+
			" qty DECIMAL(10,2) NOT NULL DEFAULT 1.50,"+
			" created "+createdType+" NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,"+
			" note VARCHAR(100) NULL,"+
			" twice "+twiceDef+","+
			" PRIMARY KEY (id),"+
			" KEY idx_note (note(10), created DESC),"+
			functionalKey+
			fulltextKey+
			" CONSTRAINT fk_parent FOREIGN KEY (parent_id, code) REFERENCES parent (id, code) ON DELETE CASCADE ON UPDATE RESTRICT,"+
			" CONSTRAINT ck_qty CHECK (qty >= 0))",
	)
	s := openSnapshot(t, cfg, db)
	defs, err := s.Defs(context.Background())
	if err != nil {
		t.Fatalf("Defs: %v", err)
	}

	child, ok := defs["child"]
	if !ok {
		t.Fatalf("no definition of child in %v", defs)
	}
	cols := make([]string, len(child.Columns))
	for i, c := range child.Columns {
		cols[i] = c.Name
	}
	if want := []string{"id", "parent_id", "code", "qty", "created", "note", "twice"}; !reflect.DeepEqual(cols, want) {
		t.Errorf("columns = %v, want %v", cols, want)
	}
	byName := map[string]ColumnDef{}
	for _, c := range child.Columns {
		byName[c.Name] = c
	}
	// MariaDB (and MySQL before 8.0.19) report the display width of integers.
	wantType := "bigint unsigned"
	if mariadb || mysql57 {
		wantType = "bigint(20) unsigned"
	}
	if c := byName["parent_id"]; c.Type != wantType || c.DataType != "bigint" || !c.Nullable || c.Default != nil {
		t.Errorf("parent_id = %+v", c)
	}
	if c := byName["code"]; c.Default == nil || *c.Default != "x" || c.Nullable {
		t.Errorf("code = %+v", c)
	}
	if c := byName["qty"]; c.Default == nil || *c.Default != "1.50" || c.Type != "decimal(10,2)" {
		t.Errorf("qty = %+v", c)
	}
	// MariaDB writes the function as current_timestamp().
	if c := byName["created"]; c.Default == nil || !c.DefaultExpr || !c.OnUpdate ||
		strings.ToUpper(strings.TrimSuffix(*c.Default, "()")) != "CURRENT_TIMESTAMP" {
		t.Errorf("created = %+v", c)
	}
	if c := byName["id"]; !c.AutoIncrement {
		t.Errorf("id = %+v", c)
	}
	// COLLATION_NAME: the default of the server, so only its shape is checked
	// (it starts with the character set). A number has none.
	if c := byName["code"]; c.CharacterSet == "" || !strings.HasPrefix(c.Collation, c.CharacterSet+"_") {
		t.Errorf("code collation = %q, character set = %q", c.Collation, c.CharacterSet)
	}
	if c := byName["qty"]; c.Collation != "" || c.CharacterSet != "" {
		t.Errorf("qty collation = %q, character set = %q; want none", c.Collation, c.CharacterSet)
	}
	if c := byName["twice"]; c.Generated != wantGenerated {
		t.Errorf("twice = %+v", c)
	}

	idx := map[string]IndexDef{}
	for _, ix := range child.Indexes {
		idx[ix.Name] = ix
	}
	if ix := idx["PRIMARY"]; !ix.Unique || len(ix.Parts) != 1 || ix.Parts[0].Column != "id" {
		t.Errorf("PRIMARY = %+v", ix)
	}
	ix := idx["idx_note"]
	if ix.Unique || len(ix.Parts) != 2 || ix.Parts[0].Column != "note" || !ix.Parts[0].Prefix || ix.Parts[0].PrefixLen != 10 ||
		ix.Parts[1].Column != "created" || ix.Parts[1].Desc == mysql57 {
		t.Errorf("idx_note = %+v", ix)
	}
	if ix := idx["ft_note"]; !mysql55 && ix.Kind != "FULLTEXT" {
		t.Errorf("ft_note = %+v", ix)
	}
	functional := 0
	for _, ix := range child.Indexes {
		for _, p := range ix.Parts {
			if p.Column == "" {
				functional++
			}
		}
	}
	if functional != wantFunctional {
		t.Errorf("functional key parts = %d, want %d; indexes %+v", functional, wantFunctional, child.Indexes)
	}

	if len(child.ForeignKeys) != 1 {
		t.Fatalf("foreign keys = %+v", child.ForeignKeys)
	}
	fk := child.ForeignKeys[0]
	if fk.Name != "fk_parent" || fk.RefSchema != db || fk.RefTable != "parent" ||
		!reflect.DeepEqual(fk.Columns, []string{"parent_id", "code"}) ||
		!reflect.DeepEqual(fk.RefColumns, []string{"id", "code"}) ||
		fk.OnDelete != "CASCADE" || fk.OnUpdate != "RESTRICT" {
		t.Errorf("fk = %+v", fk)
	}
	if mysql57 {
		if len(child.Checks) != 0 {
			t.Errorf("checks = %+v, want none", child.Checks)
		}
	} else {
		// MySQL writes the clause as (`qty` >= 0), MariaDB without the parentheses.
		if len(child.Checks) != 1 || child.Checks[0].Name != "ck_qty" || !child.Checks[0].Enforced ||
			!strings.Contains(child.Checks[0].Clause, "`qty`") || !strings.Contains(child.Checks[0].Clause, ">=") {
			t.Errorf("checks = %+v, want ck_qty on qty, enforced", child.Checks)
		}
	}
	if got := defs["parent"].Indexes; len(got) != 3 {
		t.Errorf("parent indexes = %+v", got)
	}
}

// A CHECK written on a column is read like one written on the table, and
// NOT ENFORCED (MySQL 8.0.16+ only) is told apart. The list is sorted by name.
func TestDefsChecks(t *testing.T) {
	cfg, db, conn := testDB(t)
	if isMySQL5(t, conn) {
		t.Skip("MySQL 5.7, 5.6 and 5.5 parse a CHECK and ignore it")
	}
	// MariaDB takes no CONSTRAINT name on a column and has no NOT ENFORCED, so
	// there the column's CHECK is looked up by its expression, not its name.
	colCheck, notEnforced, wantN := "CONSTRAINT ck_z CHECK (a > 0)", ", CONSTRAINT ck_b CHECK (a < 100) NOT ENFORCED", 3
	if isMariaDB(t, conn) {
		colCheck, notEnforced, wantN = "CHECK (a > 0)", "", 2
	}
	mustExec(t, conn, "CREATE TABLE t (a INT "+colCheck+", name VARCHAR(10), "+
		"CONSTRAINT ck_c CHECK (name <> 'x')"+notEnforced+")")
	defs, err := openSnapshot(t, cfg, db).Defs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	checks := defs["t"].Checks
	if len(checks) != wantN {
		t.Fatalf("checks = %+v, want %d", checks, wantN)
	}
	if !slices.IsSortedFunc(checks, func(a, b CheckDef) int { return cmp.Compare(a.Name, b.Name) }) {
		t.Errorf("checks are not sorted by name: %+v", checks)
	}
	find := func(sub string) (CheckDef, bool) {
		for _, c := range checks {
			if strings.Contains(c.Clause, sub) {
				return c, true
			}
		}
		return CheckDef{}, false
	}
	if c, ok := find("> 0"); !ok || !c.Enforced || !strings.Contains(c.Clause, "`a`") {
		t.Errorf("the CHECK on a column = %+v (found %v), want it enforced", c, ok)
	}
	if c, ok := find("<> "); !ok || c.Name != "ck_c" || !c.Enforced || !strings.Contains(c.Clause, "'x'") {
		t.Errorf("ck_c = %+v (found %v), want an enforced CHECK with the literal", c, ok)
	}
	if notEnforced != "" {
		if c, ok := find("100"); !ok || c.Name != "ck_b" || c.Enforced {
			t.Errorf("ck_b = %+v (found %v), want NOT ENFORCED", c, ok)
		}
	}
}

func TestDefsSkipViews(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn, "CREATE TABLE t (id INT PRIMARY KEY)", "CREATE VIEW v AS SELECT id FROM t")
	defs, err := openSnapshot(t, cfg, db).Defs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := defs["v"]; ok {
		t.Errorf("a view has a definition: %v", defs)
	}
	if _, ok := defs["t"]; !ok {
		t.Errorf("no definition of t: %v", defs)
	}
}
