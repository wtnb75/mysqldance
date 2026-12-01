package dump

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/naming"
)

// requireTiDB skips the test unless the test server is TiDB. These tests check
// what only TiDB does; the rest of the suite runs on every server.
func (e *env) requireTiDB(t *testing.T) {
	t.Helper()
	if !e.isTiDB(t) {
		t.Skip("TiDB only")
	}
}

// TestTiDBRoundTrip dumps a TiDB (v8.5.7) database with what TiDB can create
// (generated columns, an expression default, JSON, BIT, an empty BLOB, a prefix
// key, a foreign key, two levels of views), restores it into TiDB and compares
// every row, then restores the same files into MySQL 8.4 (when
// MYSQLDANCE_TEST_RESTORE_DSN names one) and compares again (B-149).
func TestTiDBRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.requireTiDB(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE md ("+
			" id INT NOT NULL PRIMARY KEY,"+
			" a VARCHAR(20) DEFAULT NULL,"+
			" b VARCHAR(40) NOT NULL DEFAULT 'it''s \\\\ ok',"+
			" u VARCHAR(40) NULL,"+
			" bits BIT(5) NULL,"+
			" bl BLOB NULL,"+
			" j JSON NULL,"+
			" dec_ DECIMAL(20,6) NULL,"+
			" f FLOAT NULL,"+
			" yr YEAR NULL,"+
			" d3 DATETIME(3) NULL,"+
			" n TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),"+
			" en ENUM('x','y') NULL,"+
			" st SET('p','q') NULL,"+
			" gs INT AS (id * 2) STORED,"+
			" gv INT AS (id + 1) VIRTUAL,"+
			" KEY ka (a(5)))",
		"INSERT INTO md (id, a, b, u, bits, bl, j, dec_, f, yr, d3, n, en, st) VALUES"+
			" (1, 'x', 'line1\\nline2 \"q\"', '日本語 😀', b'10101', 0x00FF10, '{\"b\":  1, \"a\": [1,2]}', 1234.5, 0.5, 2024,"+
			" '2024-01-02 03:04:05.678', '2024-01-02 03:04:05.123456', 'x', 'p,q'),"+
			" (2, NULL, DEFAULT, NULL, NULL, '', NULL, NULL, NULL, NULL, NULL, '2038-01-19 03:14:07.000001', NULL, NULL)",
		"CREATE TABLE fk_parent (id INT PRIMARY KEY)",
		"CREATE TABLE fk_child (id INT PRIMARY KEY, p INT, FOREIGN KEY (p) REFERENCES fk_parent (id) ON DELETE CASCADE)",
		"INSERT INTO fk_parent VALUES (1), (2)",
		"INSERT INTO fk_child VALUES (1, 1), (2, 2)",
		"CREATE TABLE nokey (a INT, b VARCHAR(10))",
		"INSERT INTO nokey VALUES (1, 'x'), (1, 'x'), (NULL, NULL)",
		// a_top needs m_mid, which needs z_base: name order is not creation order.
		"CREATE VIEW z_base AS SELECT id, b FROM md",
		"CREATE VIEW m_mid AS SELECT id FROM z_base",
		"CREATE VIEW a_top AS SELECT m.id FROM m_mid m JOIN nokey k ON k.a = m.id",
	)

	dir := t.TempDir()
	log := e.dump(t, dir, db)
	// TiDB takes no global read lock, and the snapshot alone is the dump.
	if !strings.Contains(log, "global_lock=false") || strings.Contains(log, "global read lock acquired") {
		t.Errorf("the log says a global read lock was taken on TiDB:\n%s", log)
	}
	// TiDB's own form is kept, not converted.
	schema := readFiles(t, dir)[naming.SchemaFile(db)]
	if !strings.Contains(schema, "CLUSTERED") {
		t.Errorf("the schema lacks TiDB's clustered index comment; the test checks nothing about the server's form:\n%s", schema)
	}

	before := e.contents(t, db)
	if got := before["VIEW m_mid"]; len(got) != 2 {
		t.Fatalf("m_mid rows = %q, want 2 rows", got)
	}
	e.roundTrip(t, dir, db)

	if second := restoreServer(t); second != nil {
		second.createdByDump(t, db)
		second.restore(t, dir)
		if after := second.contents(t, db); !reflect.DeepEqual(after, before) {
			t.Errorf("database %s differs after restoring into the second server\nbefore: %q\nafter:  %q", db, before, after)
		}
	}
}

// TestTiDBRefusesParallelJobs checks that --jobs above 1 stops with the reason
// before any file is written: TiDB has no FLUSH TABLES WITH READ LOCK.
func TestTiDBRefusesParallelJobs(t *testing.T) {
	e := newEnv(t)
	e.requireTiDB(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY)", "INSERT INTO t VALUES (1)")

	cfg := e.cfg
	cfg.Jobs = 2
	var log bytes.Buffer
	err := Run(context.Background(), Options{Source: cfg, DBs: []string{db}, OutDir: t.TempDir(), Log: testLogger(&log)})
	if err == nil {
		t.Fatal("Run with --jobs 2 succeeded on TiDB, want an error")
	}
	for _, want := range []string{"--jobs 2", "TiDB", "FLUSH TABLES WITH READ LOCK", "@@tidb_snapshot"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %q", err, want)
		}
	}
}
