package kanon

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"reflect"
	"testing"

	"mysqldance/internal/dump"
	"mysqldance/internal/mask"
)

// B-197: the files that a dump of a database writes are measured with the same
// result as the database itself (NULLs in one group, 'A' and 'a' in two), and a
// dump written with masking rules is measured as it is, with another k.
func TestRunDumpGivesTheReportOfTheDatabase(t *testing.T) {
	cfg, dsn := testServer(t)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	db := "mysqldance_test_" + hex.EncodeToString(buf)
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+db+"`")
		_ = conn.Close()
	})
	for _, stmt := range []string{
		"CREATE DATABASE `" + db + "`",
		"USE `" + db + "`",
		"CREATE TABLE people (id INT PRIMARY KEY, zip CHAR(8) NOT NULL, born DATE NULL, name VARCHAR(20))",
		"INSERT INTO people VALUES (1,'SECRETa','2000-01-01','n1'),(2,'SECRETa','2000-01-01','n2'),(3,'secreta','2000-01-01','n3'),(4,'SECRETb',NULL,'n4'),(5,'SECRETb',NULL,'n5'),(6,'SECRETb',NULL,'n6')",
		"CREATE TABLE empty_t (z INT)",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  "+db+".people.zip:\n    quasi: true\n  "+db+".people.born:\n    quasi: true\n"+
		"  "+db+".empty_t.z:\n    quasi: true\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	dcfg := cfg
	dcfg.Jobs = 1
	dir := t.TempDir()
	if err := dump.Run(ctx, dump.Options{Source: dcfg, DBs: []string{db}, OutDir: dir, Log: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatalf("dump: %v", err)
	}
	fromDB, err := Run(ctx, Options{Source: cfg, DBs: []string{db}, Rules: rules, K: 3})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	fromDump, err := RunDump(ctx, DumpOptions{Dir: dir, Rules: rules, K: 3})
	if err != nil {
		t.Fatalf("RunDump: %v", err)
	}
	if !reflect.DeepEqual(fromDB, fromDump) {
		t.Errorf("report of the dump = %+v\nwant (the database's) %+v", fromDump, fromDB)
	}
	if len(fromDB) != 2 || fromDB[1].Groups != 3 {
		t.Fatalf("the database's report is not the expected one: %+v", fromDB)
	}

	// A dump with the marked columns nullified: one group, so k is the row count.
	masked, err := mask.Parse([]byte("version: 1\nrules:\n  "+db+".people.zip:\n    use: nullify\n    quasi: true\n  "+db+".people.born:\n    use: nullify\n    quasi: true\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	mdir := t.TempDir()
	if err := dump.Run(ctx, dump.Options{Source: dcfg, DBs: []string{db}, OutDir: mdir, Mask: masked, Log: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatalf("masked dump: %v", err)
	}
	after, err := RunDump(ctx, DumpOptions{Dir: mdir, Rules: rules, K: 3})
	if err != nil {
		t.Fatalf("RunDump on the masked dump: %v", err)
	}
	var people TableReport
	for _, r := range after {
		if r.Table == "people" {
			people = r
		}
	}
	if people.MinK == nil || *people.MinK != 6 || people.Groups != 1 || *people.Below != 0 {
		t.Errorf("masked people = %+v, want one group of 6 and no row under k", people)
	}
}
