package source

import (
	"context"
	"database/sql"
	"testing"

	"mysqldance/internal/mask"
)

// Without a foreign key to check, nothing is sent to the server.
func TestCheckFoldedKeysSendsNothingWithoutKeys(t *testing.T) {
	inner := &recordingDriver{}
	db := sql.OpenDB(inner)
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	s := &Snapshot{conn: conn, name: "d"}
	if err := s.CheckFoldedKeys(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(inner.seen) != 0 {
		t.Errorf("statements sent: %q", inner.seen)
	}
}

func TestFoldedKeyQuery(t *testing.T) {
	k := mask.FoldedKey{
		Name: "fk", DB: "d", Table: "child", Columns: []string{"a", "b"},
		RefDB: "p", RefTable: "parent", RefColumns: []string{"x", "y"}, Bytes: []bool{true, false},
	}
	const on = "`fk_parent`.`x` = `d`.`child`.`a` AND `fk_parent`.`y` = `d`.`child`.`b`"
	want := "/*M! SET STATEMENT optimizer_switch='subquery_cache=off' FOR */ " +
		"SELECT COUNT(*) FROM `d`.`child` WHERE EXISTS (SELECT 1 FROM `p`.`parent` AS `fk_parent` WHERE " + on + ")" +
		" AND NOT EXISTS (SELECT 1 FROM `p`.`parent` AS `fk_parent` WHERE " + on +
		" AND CAST(`fk_parent`.`x` AS BINARY) = CAST(`d`.`child`.`a` AS BINARY))"
	if got := foldedKeyQuery(k, ""); got != want {
		t.Errorf("query = %s, want %s", got, want)
	}
	if got := foldedKeyQuery(k, "a = 1 OR b = 2"); got != want+" AND (a = 1 OR b = 2)" {
		t.Errorf("query with a condition = %s", got)
	}
	// The alias of the parent must not hide the child.
	k.Table = "FK_Parent"
	if got := parentAlias(k.Table); got != "fk_parent_" {
		t.Errorf("alias = %s", got)
	}
}
