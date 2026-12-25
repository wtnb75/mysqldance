package dump

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
)

// pgIncompressible returns n characters out of alphabet that PostgreSQL cannot
// compress to much less, the same on every run.
func pgIncompressible(n int, alphabet []rune) string {
	r := rand.New(rand.NewPCG(1, uint64(n)))
	out := make([]rune, n)
	for i := range out {
		out[i] = alphabet[r.IntN(len(alphabet))]
	}
	return string(out)
}

var (
	prefixASCII = []rune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	// Characters of four bytes in UTF-8.
	prefixEmoji = []rune("😀😁😂😃😄😅😆😇😈😉😊😋😌😍😎😏🌀🚀💩🧠")
)

// A non-unique index on one column prefix is restored as a hash index, so a
// long value does not stop the restore. CockroachDB has no such syntax.
func TestPostgresPrefixHashIndex(t *testing.T) {
	if pgTarget() == source.TargetCockroachDB {
		t.Skip("--target postgres uses hash; --target cockroachdb is checked by TestPostgresPrefixCockroachDB")
	}
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "index prefixes over 767 bytes")
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, body LONGTEXT, raw LONGBLOB, KEY kb (body(100)), KEY kr (raw(100)))",
		"INSERT INTO t VALUES (1, '"+pgIncompressible(10000, prefixASCII)+"', '"+pgIncompressible(10001, prefixASCII)+"')",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	if !strings.Contains(log, "hash index") {
		t.Errorf("no warning about a hash index:\n%s", log)
	}
	if pg.cockroach {
		text, err := os.ReadFile(filepath.Join(dir, naming.SchemaFile(db)))
		if err != nil {
			t.Fatal(err)
		}
		conn := pg.connect(t)
		if _, err := conn.PgConn().Exec(context.Background(), string(text)).ReadAll(); err == nil ||
			!strings.Contains(err.Error(), "hash") {
			t.Errorf("CockroachDB was expected to reject USING hash, got %v", err)
		}
		return
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	got := pgCells(t, conn, db, "SELECT length(body)::text, octet_length(raw)::text FROM t")
	if want := []string{strconv.Quote("10000"), strconv.Quote("10001")}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("restored lengths = %q, want %q", got, want)
	}
	defs := pgCells(t, conn, db, "SELECT indexdef::text FROM pg_indexes WHERE schemaname = current_schema() AND indexname <> 't__PRIMARY' ORDER BY indexname")
	if len(defs) != 2 || !strings.Contains(defs[0], "USING hash (body)") || !strings.Contains(defs[1], "USING hash (raw)") {
		t.Errorf("indexes = %q, want two hash indexes", defs)
	}
}

// Unique and multi-column prefix indexes are restored as expression indexes up
// to the largest size PostgreSQL takes, and left out beyond it.
func TestPostgresPrefixExpressionIndexes(t *testing.T) {
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "index prefixes over 767 bytes")
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	long := pgIncompressible(3000, prefixASCII)
	e.exec(t,
		"CREATE TABLE single (id INT PRIMARY KEY, a TEXT CHARACTER SET ascii, e TEXT CHARACTER SET utf8mb4, raw LONGBLOB,"+
			" wide TEXT CHARACTER SET utf8mb4,"+
			" UNIQUE KEY ua (a(2692)), UNIQUE KEY ue (e(673)), UNIQUE KEY ur (raw(2692)), UNIQUE KEY uw (wide(700)))",
		"INSERT INTO single VALUES (1, '"+long+"', '"+pgIncompressible(700, prefixEmoji)+"', '"+long+"', '"+pgIncompressible(700, prefixEmoji)+"')",
		"CREATE TABLE pair (id INT PRIMARY KEY, a TEXT CHARACTER SET ascii, b TEXT CHARACTER SET ascii, n INT NULL,"+
			" KEY ab (a(1344), b(1344)), KEY an (a(2684), n))",
		"INSERT INTO pair VALUES (1, '"+long+"', '"+pgIncompressible(3001, prefixASCII)+"', NULL), (2, '"+long+"', '"+long+"', 7)",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	if !strings.Contains(log, "is not output") {
		t.Errorf("no warning about the index that is left out:\n%s", log)
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	if got := pgCells(t, conn, db, "SELECT count(*)::text FROM single UNION ALL SELECT count(*)::text FROM pair"); strings.Join(got, ",") != strconv.Quote("1")+","+strconv.Quote("2") {
		t.Errorf("restored rows = %q", got)
	}
	got := pgCells(t, conn, db, "SELECT indexname::text FROM pg_indexes WHERE schemaname = current_schema() AND indexname NOT LIKE '%PRIMARY' ORDER BY indexname")
	want := []string{"pair__ab", "pair__an", "single__ua", "single__ue", "single__ur"}
	for i := range want {
		want[i] = strconv.Quote(want[i])
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("indexes = %q, want %q", got, want)
	}
}

// A non-unique prefix index whose whole columns always fit a btree row is
// restored as a btree over them, on PostgreSQL and CockroachDB alike, with the
// longest values the columns take.
func TestPostgresPrefixWholeColumnRestore(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	// 673 characters of four bytes are the most one btree row takes.
	long := pgIncompressible(673, prefixEmoji)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, name VARCHAR(100) CHARACTER SET utf8mb4, wide VARCHAR(673) CHARACTER SET utf8mb4,"+
			" KEY kn (name(10)), KEY kw (wide(100)), KEY kp (name(10), id))",
		"INSERT INTO t VALUES (1, '"+pgIncompressible(100, prefixEmoji)+"', '"+long+"')",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	if !strings.Contains(log, "btree on the whole") {
		t.Errorf("no warning about a btree on the whole column:\n%s", log)
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	if got := pgCells(t, conn, db, "SELECT char_length(wide)::text FROM t"); strings.Join(got, ",") != strconv.Quote("673") {
		t.Errorf("restored length = %q", got)
	}
	defs := pgCells(t, conn, db, "SELECT indexdef::text FROM pg_indexes WHERE schemaname = current_schema() AND indexname IN ('t__kn', 't__kp', 't__kw') ORDER BY indexname")
	if len(defs) != 3 {
		t.Fatalf("indexes = %q, want three", defs)
	}
	for _, def := range defs {
		if strings.Contains(def, "hash") || strings.Contains(def, "left(") {
			t.Errorf("index %q is not a btree on the whole column", def)
		}
	}
}

// A child's index on a foreign key column becomes a hash index when its
// declared size may exceed a PostgreSQL btree row, and the foreign key is
// still created after the restore (B-291).
func TestPostgresWholeColumnHashForeignKey(t *testing.T) {
	if pgTarget() == source.TargetCockroachDB {
		t.Skip("--target cockroachdb keeps the btree on the columns; --target postgres uses hash")
	}
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "indexes over 767 bytes")
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE up (id INT PRIMARY KEY, code VARCHAR(700) NOT NULL, UNIQUE KEY uq (code))",
		"CREATE TABLE uc (id INT PRIMARY KEY, code VARCHAR(700), CONSTRAINT fk_uc FOREIGN KEY (code) REFERENCES up (code))",
		"INSERT INTO up VALUES (1, 'abc')",
		"INSERT INTO uc VALUES (1, 'abc')",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	if !strings.Contains(log, "hash index") {
		t.Errorf("no warning about a hash index:\n%s", log)
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	idx := pgCells(t, conn, db, "SELECT indexdef::text FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'uc' AND indexname <> 'uc__PRIMARY'")
	if len(idx) != 1 || !strings.Contains(idx[0], "USING hash (code)") {
		t.Errorf("child indexes = %q, want one hash index on the code column", idx)
	}
	fks := pgCells(t, conn, db, "SELECT conname::text FROM pg_constraint WHERE contype = 'f' AND connamespace = current_schema()::regnamespace ORDER BY 1")
	if len(fks) != 1 || fks[0] != strconv.Quote("fk_uc") {
		t.Errorf("foreign keys = %q, want fk_uc", fks)
	}
}

// --target cockroachdb writes a non-unique prefix index as an ordinary index on
// the whole columns, even when the value is longer than a PostgreSQL btree row
// (2,704 bytes). CockroachDB restores it (B-296).
func TestPostgresPrefixCockroachDB(t *testing.T) {
	if pgTarget() != source.TargetCockroachDB {
		t.Skip("only with --target cockroachdb (task test:integration:cockroach)")
	}
	e := newEnv(t)
	e.skipBeforeMySQL57(t, "index prefixes over 767 bytes")
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	body := pgIncompressible(10000, prefixASCII)
	raw := pgIncompressible(10001, prefixASCII)
	extra := pgIncompressible(10002, prefixASCII)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY, body LONGTEXT, raw LONGBLOB, extra LONGTEXT,"+
			" KEY kb (body(100)), KEY kr (raw(100)), KEY kbx (body(10), extra(10)))",
		"INSERT INTO t VALUES (1, '"+body+"', '"+raw+"', '"+extra+"')",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	if strings.Contains(log, "hash index") || strings.Contains(log, "USING hash") {
		t.Errorf("cockroachdb target reported a hash index:\n%s", log)
	}
	if !strings.Contains(log, "btree on the whole") {
		t.Errorf("no warning about an index on the whole columns:\n%s", log)
	}
	schema, err := os.ReadFile(filepath.Join(dir, naming.SchemaFile(db)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(schema), "USING hash") || strings.Contains(string(schema), "left(") ||
		strings.Contains(string(schema), "substring(") {
		t.Errorf("schema has hash or expression indexes:\n%s", schema)
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	got := pgCells(t, conn, db, "SELECT length(body)::text, octet_length(raw)::text, length(extra)::text FROM t")
	want := strconv.Quote("10000") + "," + strconv.Quote("10001") + "," + strconv.Quote("10002")
	if strings.Join(got, ",") != want {
		t.Errorf("restored lengths = %q, want %q", got, want)
	}
	defs := pgCells(t, conn, db, "SELECT indexdef::text FROM pg_indexes WHERE schemaname = current_schema() AND indexname IN ('t__kb', 't__kr', 't__kbx') ORDER BY indexname")
	if len(defs) != 3 {
		t.Fatalf("indexes = %q, want three", defs)
	}
	for _, def := range defs {
		if strings.Contains(def, "hash") || strings.Contains(def, "left(") || strings.Contains(def, "substring(") {
			t.Errorf("index %q is not on the whole columns", def)
		}
	}
}
