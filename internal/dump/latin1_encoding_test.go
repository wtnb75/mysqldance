package dump

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/writer"
)

// latin1EncodingsFixture is a table whose latin1 columns hold cp932 and EUC-JP
// bytes (design 14.9.1): "cp" for cp932, "eu" for EUC-JP, "plain" a real latin1
// value that is not named.
func (e *env) latin1EncodingsFixture(t *testing.T) string {
	t.Helper()
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE t (id INT PRIMARY KEY,"+
			" cp VARCHAR(100) CHARACTER SET latin1,"+
			" eu VARCHAR(100) CHARACTER SET latin1,"+
			" plain VARCHAR(100) CHARACTER SET latin1)",
		"INSERT INTO t VALUES "+
			"(1, 0x93FA967B8CEA82CC8365834C83588367, 0xC6FCCBDCB8ECA4CEA5C6A5ADA5B9A5C8, 0xE9),"+
			"(2, 0x874087418742878A8760, 0x8EC38EBD8EC4, 'x'),"+
			"(3, 0xEEE0ED95, NULL, NULL),"+
			"(4, 0x8160, NULL, NULL),"+
			"(5, NULL, NULL, NULL)",
	)
	return db
}

func latin1EncodingWants() []string {
	return []string{
		`"1","日本語のテキスト","日本語のテキスト"`,
		`"2","①②③㈱㌔","ﾃｽﾄ"`,
		`"3","髙﨑",NULL`,
		`"4","～",NULL`,
		`"5",NULL,NULL`,
	}
}

func encHex(s string) string { return strings.ToUpper(hex.EncodeToString([]byte(s))) }

// The cp932 and EUC-JP values come out as the UTF-8 text they stand for on the
// sqlite, postgres and mysql targets (B-260, design 14.9.4). For mysql the
// columns are also declared utf8mb4 and restore as that text; the plain latin1
// column that is not named stays as it was.
func TestLatin1AsCP932AndEUCJPWritesUTF8(t *testing.T) {
	specsFor := func(db string) []string {
		return []string{db + ".t.cp=cp932", db + ".t.eu=eucjp"}
	}
	t.Run("sqlite", func(t *testing.T) {
		e := newEnv(t)
		db := e.latin1EncodingsFixture(t)
		dir := t.TempDir()
		if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
			Writer: writer.NewSQLite(datafile.Options{}), Latin1As: specsFor(db)}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		lite := restoreSQLite(t, dir)
		if got := cells(t, lite, "SELECT CAST(id AS TEXT), cp, eu FROM t ORDER BY id"); !reflect.DeepEqual(got, latin1EncodingWants()) {
			t.Errorf("restored rows:\n%q\nwant\n%q", got, latin1EncodingWants())
		}
	})

	t.Run("postgres", func(t *testing.T) {
		e := newEnv(t)
		pg := newPGEnv(t)
		db := e.latin1EncodingsFixture(t)
		dir := t.TempDir()
		if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
			Writer: writer.NewPostgres(datafile.Options{}), Latin1As: specsFor(db)}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		pg.restore(t, dir)
		if got := pgCells(t, pg.connect(t), db, "SELECT id::text, cp, eu FROM t ORDER BY id"); !reflect.DeepEqual(got, latin1EncodingWants()) {
			t.Errorf("restored rows:\n%q\nwant\n%q", got, latin1EncodingWants())
		}
	})

	t.Run("mysql", func(t *testing.T) {
		e := newEnv(t)
		if !e.rewriteSupported(t) {
			t.Skip("--latin1-as with --target mysql is for MySQL 8.0 and 8.4")
		}
		db := e.latin1EncodingsFixture(t)
		dir := t.TempDir()
		if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
			Latin1As: specsFor(db)}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		target := e.restoreTarget(t, db)
		target.restore(t, dir)
		got := target.rowsOf(t, "SELECT id, HEX(cp), HEX(eu), HEX(plain) FROM `"+db+"`.t ORDER BY id")
		wantRows := []string{
			"1," + encHex("日本語のテキスト") + "," + encHex("日本語のテキスト") + ",E9",
			"2," + encHex("①②③㈱㌔") + "," + encHex("ﾃｽﾄ") + ",78",
			"3," + encHex("髙﨑") + ",NULL,NULL",
			"4," + encHex("～") + ",NULL,NULL",
			"5,NULL,NULL,NULL",
		}
		if !reflect.DeepEqual(got, wantRows) {
			t.Errorf("restored rows:\n%q\nwant\n%q", got, wantRows)
		}
		cols := target.rowsOf(t, "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS"+
			" WHERE TABLE_SCHEMA = ? AND TABLE_NAME = 't' AND COLUMN_NAME <> 'id' ORDER BY ORDINAL_POSITION", db)
		wantCols := []string{"cp,utf8mb4", "eu,utf8mb4", "plain,latin1"}
		if !reflect.DeepEqual(cols, wantCols) {
			t.Errorf("restored columns:\n%q\nwant\n%q", cols, wantCols)
		}
	})
}

// --latin1-as SPEC=utf8 gives the same output as the alias --latin1-as-utf8 SPEC.
func TestLatin1AsUTF8AliasIsTheSameOutput(t *testing.T) {
	e := newEnv(t)
	db := e.latin1UTF8Fixture(t)
	run := func(opt Options) map[string]string {
		dir := t.TempDir()
		opt.Source, opt.DBs, opt.OutDir = e.cfg, []string{db}, dir
		opt.Writer = writer.NewSQLite(datafile.Options{})
		if err := Run(context.Background(), opt); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readFiles(t, dir)
	}
	alias := run(Options{Latin1AsUTF8: []string{db + ".t.s"}})
	flag := run(Options{Latin1As: []string{db + ".t.s=utf8"}})
	if !reflect.DeepEqual(alias, flag) {
		t.Error("--latin1-as SPEC=utf8 and --latin1-as-utf8 SPEC give different output")
	}
}

// A value that cannot be decoded as the encoding of its column stops the run,
// names the table, the column and the key of the row, keeps the value out of
// the message and leaves no output file behind (B-260).
func TestLatin1AsUndecodableValueStopsTheRun(t *testing.T) {
	e := newEnv(t)
	for _, tt := range []struct {
		name, enc, hex, label string
	}{
		{"cp932 C1", "cp932", "80", "cp932"},
		{"cp932 user-defined", "cp932", "F040", "cp932"},
		{"eucjp undefined", "eucjp", "A1", "EUC-JP"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := uniqueName(t)
			e.createDB(t, db)
			e.exec(t,
				"CREATE TABLE t (id INT PRIMARY KEY, x VARCHAR(20) CHARACTER SET latin1)",
				"INSERT INTO t VALUES (1, 'ok'), (7, 0x"+tt.hex+")",
			)
			dir := filepath.Join(t.TempDir(), "out")
			err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
				Writer: writer.NewSQLite(datafile.Options{}), Latin1As: []string{db + ".t.x=" + tt.enc}})
			if err == nil {
				t.Fatal("the run did not stop")
			}
			for _, want := range []string{"`t`", "`x`", "`id`=7", tt.label, "but --latin1-as reads the column as "} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if strings.Contains(strings.ToUpper(err.Error()), tt.hex) || strings.Contains(err.Error(), "ok") {
				t.Errorf("error carries the value: %v", err)
			}
			entries, _ := os.ReadDir(dir)
			for _, en := range entries {
				if en.Name() != lockFileName {
					t.Errorf("the failed run left %s in the output directory", en.Name())
				}
			}
		})
	}
}

// One column named with two different encodings is an error before the output
// directory is touched (B-260).
func TestLatin1AsConflictingEncodingsTouchesNothing(t *testing.T) {
	e := newEnv(t)
	db := e.latin1EncodingsFixture(t)
	dir := filepath.Join(t.TempDir(), "out")
	err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir,
		Writer:   writer.NewSQLite(datafile.Options{}),
		Latin1As: []string{db + ".t.cp=cp932", db + ".t.*=eucjp"}})
	if err == nil {
		t.Fatal("Run succeeded, want an error")
	}
	for _, want := range []string{"cp", "cp932", "eucjp", "different encodings"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the output directory was created (stat err = %v)", err)
	}
}
