package dump

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mysqldance/internal/finding"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
)

// MariaDB returns NULL for a HEX larger than max_allowed_packet (B-278). A value
// over half of it with a code cp932 does not assign stops a --target mysql dump
// instead of being written as "?", and check reports it as an error. On MySQL 5.5
// to 8.4 the HEX was seen not to be NULL inside the server, so the test is for
// MariaDB only; how MySQL returns it to the client is not tested.
func TestHexOverMaxAllowedPacketOnAServer(t *testing.T) {
	e := newEnv(t)
	var version string
	var maxPacket int
	if err := e.admin.QueryRowContext(context.Background(), "SELECT VERSION(), @@global.max_allowed_packet").
		Scan(&version, &maxPacket); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(version, "MariaDB") {
		t.Skip("only MariaDB gives NULL for a HEX over max_allowed_packet")
	}
	if maxPacket > 64<<20 {
		t.Skipf("max_allowed_packet %d is too large for the test values", maxPacket)
	}
	// The server builds the value, so the statement stays small. It is left as it
	// is: the setting is not changed, other tests use the same server.
	n := strconv.Itoa(maxPacket * 6 / 10)

	t.Run("a lost value stops the dump and check counts it", func(t *testing.T) {
		db := uniqueName(t)
		e.createDB(t, db)
		e.exec(t,
			"CREATE TABLE t (id INT PRIMARY KEY, v LONGTEXT CHARACTER SET cp932)",
			"INSERT INTO t VALUES (1, 'a'), (2, CONCAT(REPEAT(_cp932 'a', "+n+"), _cp932 X'8540'))",
		)

		dir := t.TempDir()
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir})
		if err == nil {
			t.Fatal("the dump did not stop")
		}
		for _, want := range []string{db + ".t", `column "v"`, "max_allowed_packet"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "aaaa") {
			t.Error("error holds a value")
		}
		// The lock file is the run's own; nothing else may be left.
		entries, _ := os.ReadDir(dir)
		for _, en := range entries {
			if en.Name() != ".mysqldance.lock" {
				t.Errorf("the failed run left %s in the output directory", en.Name())
			}
		}

		fs, err := source.InspectWith(context.Background(), e.cfg, []string{db}, source.InspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var found int
		for _, f := range fs {
			if f.ID == "C17" {
				found++
				if f.Object != db+".t.v" || f.Severity != finding.Error ||
					!strings.Contains(f.Message, "1 value(s)") || !strings.Contains(f.Message, "stops on 1 of them") {
					t.Errorf("%+v", f)
				}
			}
		}
		if found != 1 {
			t.Errorf("%d results of C17, want 1", found)
		}
	})

	// The mark of a missing HEX comes from a COALESCE (B-238), which must not be
	// dropped for a column that cannot hold NULL.
	t.Run("a lost value of a NOT NULL column stops the dump", func(t *testing.T) {
		db := uniqueName(t)
		e.createDB(t, db)
		e.exec(t,
			"CREATE TABLE t (id INT PRIMARY KEY, v LONGTEXT CHARACTER SET cp932 NOT NULL)",
			"INSERT INTO t VALUES (1, CONCAT(REPEAT(_cp932 'a', "+n+"), _cp932 X'8540'))",
		)
		err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "max_allowed_packet") {
			t.Errorf("err = %v, want the stop on max_allowed_packet", err)
		}
	})

	t.Run("a large value that makes the trip is written as before", func(t *testing.T) {
		db := uniqueName(t)
		e.createDB(t, db)
		// Over two thirds of max_allowed_packet, so the utf8mb4 form that the
		// round trip is judged by is larger than it (1.2 times).
		n := strconv.Itoa(maxPacket * 8 / 10)
		e.exec(t,
			"CREATE TABLE t (id INT PRIMARY KEY, v LONGTEXT CHARACTER SET cp932)",
			// Hiragana A: 2 bytes in cp932, 3 in utf8mb4.
			"INSERT INTO t VALUES (1, REPEAT(_cp932 X'82A0', "+n+" DIV 2))",
		)
		dir := t.TempDir()
		if err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, naming.DataFile(db, "t")))
		if err != nil {
			t.Fatal(err)
		}
		size, err := strconv.Atoi(n)
		if err != nil {
			t.Fatal(err)
		}
		if want := "(1,'" + strings.Repeat("あ", size/2) + "')"; !strings.Contains(string(data), want) {
			t.Error("the value is not written as a string literal")
		}
	})
}
