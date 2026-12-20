package source

import (
	"context"
	"strings"
	"testing"

	"mysqldance/internal/mask"
)

// resolveRule checks one rule of the form `use: ...` for db.table.column
// against what the server reports.
func resolveRule(t *testing.T, cat mask.Catalog, db, table, column, body string) error {
	t.Helper()
	reg := mask.DefaultRegistry()
	src := "version: 1\nrules:\n  " + db + "." + table + "." + column + ":\n    " + body + "\n"
	r, err := mask.Parse([]byte(src), reg)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return r.Validate(cat, reg)
}

// B-208: a CHECK constraint or a partition expression that reads the column
// makes fixed and nullify need `checked: true`. Partitions are read on every
// server; CHECK is read where the server keeps it (not on MySQL 5.7, 5.6, 5.5).
func TestMaskCatalogReadsChecksAndPartitions(t *testing.T) {
	cfg, db, conn := testDB(t)
	mustExec(t, conn,
		"CREATE TABLE part_cols (id INT, region VARCHAR(10), note VARCHAR(10) NULL) "+
			"PARTITION BY RANGE COLUMNS(region) (PARTITION p0 VALUES LESS THAN ('m'), PARTITION p1 VALUES LESS THAN (MAXVALUE))",
		"CREATE TABLE part_expr (id INT, grp INT, note VARCHAR(10) NULL) "+
			"PARTITION BY RANGE (grp + 1) SUBPARTITION BY HASH (id) SUBPARTITIONS 2 "+
			"(PARTITION p0 VALUES LESS THAN (10), PARTITION p1 VALUES LESS THAN MAXVALUE)",
	)
	hasCheck := !isMySQL5(t, conn)
	if hasCheck {
		mustExec(t, conn, "CREATE TABLE chk (id INT, status VARCHAR(10) NULL, other VARCHAR(10) NULL, "+
			"CONSTRAINT ck_status CHECK (status <> ''), CONSTRAINT ck_lit CHECK (id <> 0 OR status <> 'other'))")
	}
	cat, err := openSnapshot(t, cfg, db).MaskCatalog(context.Background(), []string{db})
	if err != nil {
		t.Fatalf("MaskCatalog: %v", err)
	}

	need := func(table, column, use, want string) {
		t.Helper()
		err := resolveRule(t, cat, db, table, column, use)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "checked: true") {
			t.Errorf("%s.%s without checked: err = %v, want one with %q and `checked: true`", table, column, err, want)
		}
		if err := resolveRule(t, cat, db, table, column, use+"\n    checked: true"); err != nil {
			t.Errorf("%s.%s with checked: true: %v", table, column, err)
		}
	}
	pass := func(table, column, use string) {
		t.Helper()
		if err := resolveRule(t, cat, db, table, column, use); err != nil {
			t.Errorf("%s.%s: %v, want none", table, column, err)
		}
	}

	need("part_cols", "region", "use: fixed\n    value: x", "RANGE COLUMNS partition")
	pass("part_cols", "note", "use: nullify")
	need("part_expr", "grp", "use: nullify", "RANGE partition")
	need("part_expr", "id", "use: nullify", "HASH subpartition")
	pass("part_expr", "note", "use: nullify")
	if hasCheck {
		need("chk", "status", "use: fixed\n    value: x", `CHECK constraint "ck_status"`)
		need("chk", "id", "use: nullify", `CHECK constraint "ck_lit"`)
		// The name is in a string literal of ck_lit only.
		pass("chk", "other", "use: fixed\n    value: x")
	}
}
