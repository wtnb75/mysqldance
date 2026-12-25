package dump

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/writer"
)

// pgEnv is a PostgreSQL database of its own for one test, reached through the
// DSN in MYSQLDANCE_TEST_PG_DSN (a superuser, e.g.
// postgres://postgres:pg@127.0.0.1:5432/postgres?sslmode=disable). The tests
// skip without it; the PostgreSQL tests also need MySQL.
//
// The server may be CockroachDB instead of PostgreSQL (task
// test:integration:cockroach, B-150): cockroach says so, and a test that
// checks what is PostgreSQL's own reads the difference or skips with a reason.
type pgEnv struct {
	config    *pgx.ConnConfig // connects to the database created for this test
	cockroach bool            // the server is CockroachDB, not PostgreSQL
}

// isCockroach reports whether the server behind conn is CockroachDB. Its
// version() starts with "CockroachDB CCL ..."; PostgreSQL's starts with
// "PostgreSQL ...".
func isCockroach(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var version string
	if err := conn.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil {
		return false, err
	}
	return strings.Contains(version, "CockroachDB"), nil
}

// dropDatabaseSQL drops name together with the sessions that still use it.
// PostgreSQL has WITH (FORCE) for that; CockroachDB has no such option, and
// CASCADE is enough there (its DROP DATABASE does not wait for sessions).
func dropDatabaseSQL(name string, cockroach bool) string {
	drop := "DROP DATABASE IF EXISTS " + pgx.Identifier{name}.Sanitize()
	if cockroach {
		return drop + " CASCADE"
	}
	return drop + " WITH (FORCE)"
}

func newPGEnv(t *testing.T) *pgEnv {
	t.Helper()
	admin := os.Getenv("MYSQLDANCE_TEST_PG_DSN")
	if admin == "" {
		t.Skip("MYSQLDANCE_TEST_PG_DSN is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	cockroach, err := isCockroach(ctx, conn)
	if err != nil {
		_ = conn.Close(ctx)
		t.Fatal(err)
	}
	name := uniqueName(t)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		_ = conn.Close(ctx)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(ctx, dropDatabaseSQL(name, cockroach)); err != nil {
			t.Errorf("drop database %s: %v", name, err)
		}
		_ = conn.Close(ctx)
	})
	cfg, err := pgx.ParseConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	// Connect with the config itself: its ConnString() is still admin, so it
	// does not carry the database set here.
	cfg.Database = name
	return &pgEnv{config: cfg, cockroach: cockroach}
}

func (p *pgEnv) connect(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.ConnectConfig(context.Background(), p.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// restore runs every *.sql file of dir in file-name order, each in a session
// of its own, like the official image's entrypoint (one psql per file): a
// setting made by one file does not reach the next.
func (p *pgEnv) restore(t *testing.T, dir string) {
	t.Helper()
	for _, name := range sqlFiles(t, dir) {
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.ConnectConfig(context.Background(), p.config)
		if err != nil {
			t.Fatal(err)
		}
		// ReadAll runs the script on the simple protocol, many statements at once.
		_, err = conn.PgConn().Exec(context.Background(), string(text)).ReadAll()
		_ = conn.Close(context.Background())
		if err != nil {
			t.Fatalf("PostgreSQL rejected %s: %v", name, err)
		}
	}
}

// connect and restore reach the database newPGEnv created, not the one named in
// MYSQLDANCE_TEST_PG_DSN: a shared database would keep the schemas one test (or
// an earlier run) restored, and the next restore would collide with them.
func TestPostgresEnvUsesItsOwnDatabase(t *testing.T) {
	pg := newPGEnv(t)
	dir := t.TempDir()
	script := "CREATE TABLE public.restored_in AS SELECT current_database()::text AS db;\n"
	if err := os.WriteFile(filepath.Join(dir, "restored_in.sql"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	pg.restore(t, dir)
	conn := pg.connect(t)

	for _, c := range []struct{ name, query string }{
		{"connect", "SELECT current_database()::text"},
		{"restore", "SELECT db FROM public.restored_in"},
	} {
		var got string
		if err := conn.QueryRow(context.Background(), c.query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != pg.config.Database {
			t.Errorf("%s reaches database %q, want %q", c.name, got, pg.config.Database)
		}
	}
}

// pgCells runs query in schema and renders every cell like cells does; the
// query casts what it selects to text.
func pgCells(t *testing.T, conn *pgx.Conn, schema, query string) []string {
	t.Helper()
	ctx := context.Background()
	if _, err := conn.Exec(ctx, "SET search_path = "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			t.Fatal(err)
		}
		line := make([]string, len(vals))
		for i, v := range vals {
			switch x := v.(type) {
			case nil:
				line[i] = "NULL"
			case string:
				line[i] = strconv.Quote(x)
			default:
				t.Fatalf("%s: column %d is %T; cast it to text", query, i+1, v)
			}
		}
		out = append(out, strings.Join(line, ","))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// pgTarget is the --target the PostgreSQL tests dump with: postgres by default,
// or cockroachdb in task test:integration:cockroach (MYSQLDANCE_TEST_PG_TARGET).
func pgTarget() string {
	if target := os.Getenv("MYSQLDANCE_TEST_PG_TARGET"); target != "" {
		return target
	}
	return source.TargetPostgres
}

// newPGWriter returns the writer of pgTarget.
func newPGWriter(data datafile.Options) *writer.Postgres {
	if pgTarget() == source.TargetCockroachDB {
		return writer.NewCockroachDB(data)
	}
	return writer.NewPostgres(data)
}

func (e *env) dumpPostgres(t *testing.T, dir string, data datafile.Options, dbs ...string) string {
	t.Helper()
	w := newPGWriter(data)
	var log bytes.Buffer
	err := Run(context.Background(), Options{
		Source: e.cfg, DBs: dbs, OutDir: dir, Log: testLogger(&log), Writer: w,
	})
	if err != nil {
		t.Fatalf("Run(%v): %v", dbs, err)
	}
	return log.String()
}

func postgresFixture(t *testing.T, e *env) string {
	t.Helper()
	e.skipBeforeMySQL57(t, "JSON type or generated columns, which this fixture has")
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE parent (id BIGINT UNSIGNED NOT NULL PRIMARY KEY, code VARCHAR(10) NOT NULL, UNIQUE KEY uk_code (code))",
		"CREATE TABLE child ("+
			" id INT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
			" parent_id BIGINT UNSIGNED NULL,"+
			" qty DECIMAL(10,2) NOT NULL DEFAULT 1.50,"+
			" flags BIT(64) NULL, small BIT(5) NULL, data BLOB NULL, f DOUBLE NULL, d DATE NULL,"+
			" dt DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), ts TIMESTAMP NULL, tm TIME(3) NULL,"+
			" j JSON NULL, note TEXT NULL, e ENUM('a','b') NULL, st SET('x','y','z') NULL, yr YEAR NULL,"+
			" KEY idx_d (d, id DESC),"+
			" CONSTRAINT fk_parent FOREIGN KEY (parent_id) REFERENCES parent (id) ON DELETE CASCADE)",
		"CREATE TABLE flags ("+
			" id INT PRIMARY KEY, b1 BOOLEAN NOT NULL DEFAULT TRUE, b2 TINYINT(1) NULL, b3 TINYINT(1) UNSIGNED NULL,"+
			" t4 TINYINT NULL, tu TINYINT UNSIGNED NULL, su SMALLINT UNSIGNED NULL, iu INT UNSIGNED NULL)",
		"CREATE TABLE nokey (a INT, b VARCHAR(10))",
		"CREATE TABLE gen (id INT PRIMARY KEY, x INT, y INT AS (x * 2) STORED)",
		"CREATE TABLE empty_t (id INT PRIMARY KEY)",
		"CREATE VIEW v AS SELECT id FROM child",

		"INSERT INTO parent VALUES (18446744073709551615, 'max'), (1, 'one')",
		"INSERT INTO child (parent_id, qty, flags, small, data, f, d, dt, ts, tm, j, note, e, st, yr) VALUES"+
			" (18446744073709551615, 1.10, X'FFFFFFFFFFFFFFFF', b'10101', X'00FF41', 1.5, '2024-02-29', '2024-02-29 01:02:03.456',"+
			"  '2024-03-01 12:00:00', '-838:59:59', '{\"a\": 1}', 'line1\nline2\r\nit''s \\\\ \"q\" 日本語 😀', 'b', 'x,z', 2155),"+
			" (1, -0.05, b'1', 0, '', -2.25, '1000-01-01', '2000-01-01 00:00:00', '1970-01-01 00:00:01', '838:59:59', 'null', '', 'a', '', 1901),"+
			" (NULL, DEFAULT, NULL, NULL, NULL, NULL, NULL, '2001-01-01 00:00:00', NULL, '00:00:01.5', NULL, NULL, NULL, NULL, NULL)",
		"INSERT INTO flags (id, b2, b3, t4, tu, su, iu) VALUES (1, 1, 1, -128, 255, 65535, 4294967295), (2, 0, 0, 127, 0, 0, 0), (3, NULL, NULL, NULL, NULL, NULL, NULL)",
		"INSERT INTO nokey VALUES (1, 'x'), (1, 'x'), (NULL, NULL), (0, '')",
		"INSERT INTO gen (id, x) VALUES (1, 2), (2, NULL)",
	)
	return db
}

// The acceptance test: the PostgreSQL files restore into a real PostgreSQL, one
// session per file, and the row counts and the values match the source.
func TestPostgresRoundTrip(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := postgresFixture(t, e)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)

	// Nothing PostgreSQL cannot hold is dropped without a word.
	for _, want := range []string{"generated column `y` is not output"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "view `v`") {
		t.Errorf("a view that converts was reported:\n%s", log)
	}
	want := []string{naming.SchemaFile(db), naming.ConstraintsFile(db)}
	for _, tb := range []string{"child", "empty_t", "flags", "gen", "nokey", "parent"} {
		want = append(want, naming.DataFile(db, tb))
	}
	if got := sqlFiles(t, dir); !reflect.DeepEqual(got, sortedCopy(want)) {
		t.Errorf("files = %v, want %v", got, sortedCopy(want))
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	qualified := func(table string) string { return "`" + db + "`.`" + table + "`" }
	for _, c := range []struct{ name, mysql, postgres string }{
		{"parent", "SELECT id, code FROM " + qualified("parent") + " ORDER BY id",
			"SELECT id::text, code::text FROM parent ORDER BY id"},
		{"child",
			"SELECT id, parent_id, qty, LPAD(BIN(flags+0), 64, '0'), LPAD(BIN(small+0), 5, '0'), HEX(data), f, d," +
				" DATE_FORMAT(dt, '%Y-%m-%d %H:%i:%s.%f'), DATE_FORMAT(ts, '%Y-%m-%d %H:%i:%s')," +
				// Not TIME_TO_SEC: MariaDB keeps the fraction there, MySQL drops it.
				" IF(tm < 0, -1, 1) * ((HOUR(tm) * 3600 + MINUTE(tm) * 60 + SECOND(tm)) * 1000000 + MICROSECOND(tm)), j, note, e, st, yr FROM " + qualified("child") + " ORDER BY id",
			"SELECT id::text, parent_id::text, qty::text, flags::text, small::text, upper(encode(data, 'hex')), f::text, d::text," +
				" to_char(dt, 'YYYY-MM-DD HH24:MI:SS.US'), to_char(ts AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS')," +
				" (EXTRACT(EPOCH FROM tm) * 1000000)::bigint::text, j::text, note::text, e::text, st::text, yr::text FROM child ORDER BY id"},
		{"flags",
			"SELECT id, b1, b2, b3, t4, tu, su, iu FROM " + qualified("flags") + " ORDER BY id",
			"SELECT id::text, b1::int::text, b2::int::text, b3::int::text, t4::text, tu::text, su::text, iu::text FROM flags ORDER BY id"},
		{"nokey", "SELECT a, b FROM " + qualified("nokey") + " ORDER BY a, b",
			"SELECT a::text, b::text FROM nokey ORDER BY a NULLS FIRST, b NULLS FIRST"},
		// The generated column y is not output; the stored column x is.
		{"gen", "SELECT id, x FROM " + qualified("gen") + " ORDER BY id", "SELECT id::text, x::text FROM gen ORDER BY id"},
		{"empty_t", "SELECT id FROM " + qualified("empty_t"), "SELECT id::text FROM empty_t"},
	} {
		wantRows := cells(t, my, c.mysql)
		gotRows := pgCells(t, conn, db, c.postgres)
		if !reflect.DeepEqual(gotRows, wantRows) {
			t.Errorf("table %s differs\nMySQL:      %q\nPostgreSQL: %q", c.name, wantRows, gotRows)
		}
		if len(gotRows) == 0 && c.name != "empty_t" {
			t.Errorf("table %s restored no rows", c.name)
		}
	}

	// The types the columns got.
	types := pgCells(t, conn, db, "SELECT column_name::text, data_type::text FROM information_schema.columns"+
		" WHERE table_schema = current_schema() AND table_name = 'flags' ORDER BY ordinal_position")
	wantTypes := []string{`"id","integer"`, `"b1","boolean"`, `"b2","boolean"`, `"b3","smallint"`, `"t4","smallint"`,
		`"tu","smallint"`, `"su","integer"`, `"iu","bigint"`}
	if pg.cockroach {
		// CockroachDB's integer is 64 bits wide and reports itself as bigint. The
		// restore does not depend on it: every value fits either way.
		wantTypes = []string{`"id","bigint"`, `"b1","boolean"`, `"b2","boolean"`, `"b3","smallint"`, `"t4","smallint"`,
			`"tu","smallint"`, `"su","bigint"`, `"iu","bigint"`}
	}
	if !reflect.DeepEqual(types, wantTypes) {
		t.Errorf("types of flags = %q, want %q", types, wantTypes)
	}
	// BOOLEAN DEFAULT TRUE came along.
	if got := pgCells(t, conn, db, "SELECT column_default::text FROM information_schema.columns"+
		" WHERE table_schema = current_schema() AND table_name = 'flags' AND column_name = 'b1'"); !reflect.DeepEqual(got, []string{`"true"`}) {
		t.Errorf("default of b1 = %q", got)
	}

	// Constraints and indexes came along. CockroachDB leaves confdeltype NULL on a
	// primary key where PostgreSQL has a blank, so the key is read as it is there.
	wantKeys := []string{`"child__PRIMARY"," ","p"`, `"fk_parent","c","f"`}
	if pg.cockroach {
		wantKeys = []string{`"child__PRIMARY",NULL,"p"`, `"fk_parent","c","f"`}
	}
	if got := pgCells(t, conn, db, "SELECT conname::text, confdeltype::text, contype::text FROM pg_constraint"+
		" WHERE conrelid = 'child'::regclass AND contype IN ('f','p') ORDER BY conname"); !reflect.DeepEqual(got, wantKeys) {
		t.Errorf("constraints of child = %q, want %q", got, wantKeys)
	}
	if got := pgCells(t, conn, db, "SELECT indexname::text FROM pg_indexes WHERE schemaname = current_schema()"+
		" AND tablename IN ('parent', 'child') ORDER BY indexname"); !reflect.DeepEqual(got,
		[]string{`"child__PRIMARY"`, `"child__fk_parent"`, `"child__idx_d"`, `"parent__PRIMARY"`, `"parent__uk_code"`}) {
		t.Errorf("indexes = %q", got)
	}
	if _, err := conn.Exec(context.Background(), "INSERT INTO parent VALUES (2, 'one')"); err == nil {
		t.Error("PostgreSQL accepted a duplicate of a UNIQUE key")
	}
	if _, err := conn.Exec(context.Background(), "INSERT INTO child (id, parent_id, dt) VALUES (99, 12345, now())"); err == nil {
		t.Error("PostgreSQL accepted a row that breaks the foreign key")
	}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema()"); !reflect.DeepEqual(got, []string{`"v"`}) {
		t.Errorf("views = %q, want only v", got)
	}
}

// The views that convert are restored by a real PostgreSQL and return the
// MySQL rows; the ones PostgreSQL would refuse are reported and not output, so
// the restore does not stop.
func TestPostgresViews(t *testing.T) {
	e := newEnv(t)
	// Only v_gen needs a generated column. MySQL 5.5 and 5.6 have none, so the
	// view of a generated column is left out there and the rest runs as it is.
	hasGen := !e.isMySQLBefore57(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t,
		"CREATE TABLE items (id INT NOT NULL PRIMARY KEY, grp VARCHAR(5) NOT NULL, qty INT NOT NULL, flag TINYINT(1) NOT NULL, note VARCHAR(20) NULL)",
		"INSERT INTO items VALUES (1,'a',1,1,NULL),(2,'a',3,0,'two'),(3,'b',5,1,'it''s'),(4,'c',2,0,NULL)",
		"CREATE VIEW v_basic AS SELECT id, IF(qty > 1, 'many', 'few') AS kind, CONCAT(grp, '-', id) AS tag, IFNULL(note, 'none') AS n FROM items WHERE id > 0",
		// A boolean column that is only selected is fine. (MySQL prints a
		// WHERE flag as flag <> 0, which PostgreSQL refuses; v_bool covers that.)
		"CREATE VIEW v_flag AS SELECT id, flag FROM items",
		"CREATE VIEW v_agg AS SELECT grp, COUNT(*) AS n, SUM(qty) AS q FROM items GROUP BY grp",
		"CREATE VIEW v_pk AS SELECT id, note FROM items GROUP BY id",
		"CREATE VIEW v_lim AS SELECT id FROM items ORDER BY id LIMIT 1, 2",
		"CREATE VIEW v_over AS SELECT id, tag FROM v_basic",
		// PostgreSQL refuses these when they are created.
		"CREATE VIEW v_bool AS SELECT id FROM items WHERE flag = 1",
		"CREATE VIEW v_round AS SELECT ROUND(qty / 3, 1) AS r FROM items",
		"CREATE VIEW v_use_bad AS SELECT id FROM v_bool",
	)
	if hasGen {
		// The generated column is not output, so a view that reads it would fail.
		e.exec(t,
			"CREATE TABLE gen (id INT PRIMARY KEY, x INT, y INT AS (x * 2) STORED)",
			"CREATE VIEW v_gen AS SELECT id, y FROM gen",
		)
	}
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	for _, want := range []string{
		"view `v_bool` is not output: the boolean column `flag`",
		"view `v_round` is not output: ROUND() cannot be converted to PostgreSQL",
		"view `v_use_bad` is not output: it reads the view `v_bool`, which is not output",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if want := "view `v_gen` is not output: it reads the column `y`, which is a generated column"; hasGen && !strings.Contains(log, want) {
		t.Errorf("log lacks %q:\n%s", want, log)
	}
	// The same bytes every run.
	again := t.TempDir()
	e.dumpPostgres(t, again, datafile.Options{}, db)
	a, errA := os.ReadFile(filepath.Join(dir, naming.SchemaFile(db)))
	b, errB := os.ReadFile(filepath.Join(again, naming.SchemaFile(db)))
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if !bytes.Equal(a, b) {
		t.Error("two dumps of the same database differ")
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	my := adminQuery{e}
	if got := pgCells(t, conn, db, "SELECT table_name::text FROM information_schema.views WHERE table_schema = current_schema() ORDER BY 1"); !reflect.DeepEqual(got,
		[]string{`"v_agg"`, `"v_basic"`, `"v_flag"`, `"v_lim"`, `"v_over"`, `"v_pk"`}) {
		t.Errorf("views = %q", got)
	}
	qualified := func(view string) string { return "`" + db + "`.`" + view + "`" }
	for _, c := range []struct{ name, mysql, postgres string }{
		{"v_basic", "SELECT id, kind, tag, n FROM " + qualified("v_basic") + " ORDER BY id",
			"SELECT id::text, kind::text, tag::text, n::text FROM v_basic ORDER BY id"},
		{"v_flag", "SELECT id, flag FROM " + qualified("v_flag") + " ORDER BY id",
			"SELECT id::text, flag::int::text FROM v_flag ORDER BY id"},
		{"v_agg", "SELECT grp, n, q FROM " + qualified("v_agg") + " ORDER BY grp",
			"SELECT grp::text, n::text, q::text FROM v_agg ORDER BY grp"},
		{"v_pk", "SELECT id, note FROM " + qualified("v_pk") + " ORDER BY id",
			"SELECT id::text, note::text FROM v_pk ORDER BY id"},
		{"v_lim", "SELECT id FROM " + qualified("v_lim") + " ORDER BY id", "SELECT id::text FROM v_lim ORDER BY id"},
		{"v_over", "SELECT id, tag FROM " + qualified("v_over") + " ORDER BY id", "SELECT id::text, tag::text FROM v_over ORDER BY id"},
	} {
		wantRows := cells(t, my, c.mysql)
		gotRows := pgCells(t, conn, db, c.postgres)
		if !reflect.DeepEqual(gotRows, wantRows) {
			t.Errorf("view %s differs\nMySQL:      %q\nPostgreSQL: %q", c.name, wantRows, gotRows)
		}
		if len(gotRows) == 0 {
			t.Errorf("view %s returned no rows", c.name)
		}
	}
}

// MySQL allows 64 characters in a foreign key name; PostgreSQL allows 63 bytes.
// Such a key is restored under a shortened name, the same name every run, and
// it still holds.
func TestPostgresLongForeignKeyName(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	long := strings.Repeat("fk", 32) // 64 characters, the most MySQL takes
	e.exec(t,
		"CREATE TABLE parent (id INT NOT NULL, PRIMARY KEY (id))",
		"CREATE TABLE child (id INT NOT NULL, pid INT NOT NULL, PRIMARY KEY (id), CONSTRAINT `"+long+"` FOREIGN KEY (pid) REFERENCES parent (id))",
		"INSERT INTO parent VALUES (1)",
		"INSERT INTO child VALUES (1, 1)",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	again := t.TempDir()
	e.dumpPostgres(t, again, datafile.Options{}, db)
	constraints := naming.ConstraintsFile(db)
	a, errA := os.ReadFile(filepath.Join(dir, constraints))
	b, errB := os.ReadFile(filepath.Join(again, constraints))
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if !bytes.Equal(a, b) {
		t.Error("two dumps of the same database differ")
	}
	if !strings.Contains(log, "foreign key `"+long+"` is named") {
		t.Errorf("no warning about a shortened name:\n%s", log)
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	got := pgCells(t, conn, db, "SELECT conname::text FROM pg_constraint WHERE contype = 'f' AND connamespace = current_schema()::regnamespace")
	if len(got) != 1 {
		t.Fatalf("foreign keys = %q, want 1", got)
	}
	// Ends in a hash of the whole name (a name PostgreSQL cut itself would end
	// in a piece of the name), within the limit, and starts like the original.
	name := strings.Trim(got[0], `"`)
	if len(name) > 63 || !regexp.MustCompile(`^(fk)+_[0-9a-f]{8}$`).MatchString(name) || name == long {
		t.Errorf("foreign key name %q is not a shortened %q", name, long)
	}
	if _, err := conn.Exec(context.Background(), "INSERT INTO child (id, pid) VALUES (2, 999)"); err == nil {
		t.Error("PostgreSQL accepted a row that breaks the shortened foreign key")
	}
}

// MySQL allows 64 characters in a table name; PostgreSQL allows 63 bytes, and a
// name of 22 Japanese characters is 66. Such a table is restored, with its rows,
// indexes and foreign key, under a shortened name, the same name every run,
// while its file names are still made from the MySQL name.
func TestPostgresLongTableNames(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	parent := strings.Repeat("p", 64)
	child := strings.Repeat("あ", 22) // 22 characters, 66 bytes
	e.exec(t,
		"CREATE TABLE `"+parent+"` (id INT NOT NULL, tag VARCHAR(10), PRIMARY KEY (id), UNIQUE KEY uk_tag (tag))",
		"CREATE TABLE `"+child+"` (id INT NOT NULL, pid INT NOT NULL, PRIMARY KEY (id), KEY ix_pid (pid),"+
			" CONSTRAINT fk_parent FOREIGN KEY (pid) REFERENCES `"+parent+"` (id))",
		"INSERT INTO `"+parent+"` VALUES (1, 'a'), (2, 'b')",
		"INSERT INTO `"+child+"` VALUES (10, 1), (11, 2)",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	again := t.TempDir()
	e.dumpPostgres(t, again, datafile.Options{}, db)
	if !reflect.DeepEqual(readFiles(t, dir), readFiles(t, again)) {
		t.Error("two dumps of the same database differ")
	}
	for _, name := range []string{parent, child} {
		if !strings.Contains(log, "table `"+name+"` is named") {
			t.Errorf("no warning about the shortened table %s:\n%s", name, log)
		}
		// The file name comes from the MySQL name, not the shortened one.
		if _, err := os.Stat(filepath.Join(dir, naming.DataFile(db, name))); err != nil {
			t.Errorf("no data file for %s: %v", name, err)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	tables := pgCells(t, conn, db, "SELECT tablename::text FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename")
	if len(tables) != 2 {
		t.Fatalf("tables = %q, want 2", tables)
	}
	hashed := regexp.MustCompile(`^(p+|(あ)+)_[0-9a-f]{8}$`)
	for _, name := range tables {
		name = strings.Trim(name, `"`)
		if len(name) > 63 || name == parent || name == child || !hashed.MatchString(name) {
			t.Errorf("table name %q is not a shortened name", name)
		}
	}
	// The rows came along, and the foreign key still holds.
	got := pgCells(t, conn, db, "SELECT count(*)::text FROM (SELECT 1 FROM pg_constraint WHERE contype = 'f' AND connamespace = current_schema()::regnamespace) x")
	if !reflect.DeepEqual(got, []string{`"1"`}) {
		t.Errorf("foreign keys = %q, want 1", got)
	}
	var parentTable, childTable string
	for _, name := range tables {
		name = strings.Trim(name, `"`)
		if strings.HasPrefix(name, "p") {
			parentTable = name
		} else {
			childTable = name
		}
	}
	rows := pgCells(t, conn, db, "SELECT c.id::text, p.tag FROM "+pgx.Identifier{childTable}.Sanitize()+" c JOIN "+
		pgx.Identifier{parentTable}.Sanitize()+" p ON p.id = c.pid ORDER BY c.id")
	if !reflect.DeepEqual(rows, []string{`"10","a"`, `"11","b"`}) {
		t.Errorf("rows = %q", rows)
	}
	if _, err := conn.Exec(context.Background(), "INSERT INTO "+pgx.Identifier{childTable}.Sanitize()+" (id, pid) VALUES (12, 999)"); err == nil {
		t.Error("PostgreSQL accepted a row that breaks the foreign key")
	}
}

// MySQL allows 64 characters in a column name; PostgreSQL allows 63 bytes, and a
// name of 22 Japanese characters is 66. Such a column is restored, with its
// rows, indexes and foreign key, under a shortened name. The generated column
// makes the data file list its columns, so the INSERT has to name them too.
func TestPostgresLongColumnNames(t *testing.T) {
	e := newEnv(t)
	// MySQL 5.5 and 5.6 have no generated column: there the table has none, and
	// the INSERT lists its columns only where the table has one.
	gen := " twice INT AS (id * 2) VIRTUAL,"
	if e.isMySQLBefore57(t) {
		gen = ""
	}
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	pk := strings.Repeat("k", 64)
	val := strings.Repeat("あ", 22) // 22 characters, 66 bytes
	ref := strings.Repeat("r", 64)
	e.exec(t,
		"CREATE TABLE parent (`"+pk+"` INT NOT NULL, `"+val+"` VARCHAR(10), PRIMARY KEY (`"+pk+"`), UNIQUE KEY uk_val (`"+val+"`))",
		"CREATE TABLE child (id INT NOT NULL, `"+ref+"` INT NOT NULL,"+gen+" PRIMARY KEY (id), KEY ix_ref (`"+ref+"`),"+
			" CONSTRAINT fk_parent FOREIGN KEY (`"+ref+"`) REFERENCES parent (`"+pk+"`))",
		"INSERT INTO parent VALUES (1, 'a'), (2, 'b')",
		"INSERT INTO child (id, `"+ref+"`) VALUES (10, 1), (11, 2)",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	again := t.TempDir()
	e.dumpPostgres(t, again, datafile.Options{}, db)
	if !reflect.DeepEqual(readFiles(t, dir), readFiles(t, again)) {
		t.Error("two dumps of the same database differ")
	}
	for _, name := range []string{pk, val, ref} {
		if !strings.Contains(log, "column `"+name+"` is named") {
			t.Errorf("no warning about the shortened column %s:\n%s", name, log)
		}
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	hashed := regexp.MustCompile(`^(k+|r+|(あ)+)_[0-9a-f]{8}$`)
	cols := pgCells(t, conn, db, "SELECT column_name::text FROM information_schema.columns WHERE table_schema = current_schema() AND length(column_name) > 20 ORDER BY column_name")
	if len(cols) != 3 {
		t.Fatalf("long columns = %q, want 3", cols)
	}
	var names []string
	for _, c := range cols {
		c = strings.Trim(c, `"`)
		names = append(names, c)
		if len(c) > 63 || !hashed.MatchString(c) {
			t.Errorf("column name %q is not a shortened name", c)
		}
	}
	var pkCol, refCol, valCol string
	for _, c := range names {
		switch {
		case strings.HasPrefix(c, "k"):
			pkCol = c
		case strings.HasPrefix(c, "r"):
			refCol = c
		default:
			valCol = c
		}
	}
	// The rows came along, the foreign key still holds, and the indexes exist.
	rows := pgCells(t, conn, db, "SELECT c.id::text, p."+pgx.Identifier{pkCol}.Sanitize()+"::text, p."+pgx.Identifier{valCol}.Sanitize()+" FROM child c JOIN parent p ON p."+pgx.Identifier{pkCol}.Sanitize()+" = c."+pgx.Identifier{refCol}.Sanitize()+" ORDER BY c.id")
	if !reflect.DeepEqual(rows, []string{`"10","1","a"`, `"11","2","b"`}) {
		t.Errorf("rows = %q", rows)
	}
	if _, err := conn.Exec(context.Background(), "INSERT INTO child (id, "+pgx.Identifier{refCol}.Sanitize()+") VALUES (12, 999)"); err == nil {
		t.Error("PostgreSQL accepted a row that breaks the foreign key")
	}
	idx := pgCells(t, conn, db, "SELECT count(*)::text FROM pg_indexes WHERE schemaname = current_schema()")
	if !reflect.DeepEqual(idx, []string{`"4"`}) { // parent pk and uk_val, child pk and ix_ref
		t.Errorf("indexes = %q, want 4", idx)
	}
}

// A view that reads a table and a column over 63 bytes, with an alias over the
// limit, is output under the shortened names and gives back the rows.
func TestPostgresViewOfLongNames(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	table := strings.Repeat("t", 64)
	col := strings.Repeat("あ", 22) // 22 characters, 66 bytes
	alias := strings.Repeat("a", 64)
	view := strings.Repeat("v", 64)
	e.exec(t,
		"CREATE TABLE `"+table+"` (id INT NOT NULL PRIMARY KEY, `"+col+"` VARCHAR(10) NOT NULL)",
		"INSERT INTO `"+table+"` VALUES (1, 'a'), (2, 'b')",
		"CREATE VIEW `"+view+"` AS SELECT id, `"+col+"` AS `"+alias+"` FROM `"+table+"`",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	if strings.Contains(log, "view `"+view+"` is not output") {
		t.Fatalf("the view is not output:\n%s", log)
	}
	if !strings.Contains(log, "names over 63 bytes are shortened (`"+view+"` to `") {
		t.Errorf("no caution about the shortened names:\n%s", log)
	}
	pg.restore(t, dir)
	conn := pg.connect(t)
	views := pgCells(t, conn, db, "SELECT viewname::text FROM pg_views WHERE schemaname = current_schema()")
	if len(views) != 1 {
		t.Fatalf("views = %q, want 1", views)
	}
	name := strings.Trim(views[0], `"`)
	if len(name) > 63 || name == view {
		t.Errorf("view name %q is not a shortened name", name)
	}
	shortAlias := ""
	for _, c := range pgCells(t, conn, db, "SELECT column_name::text FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = '"+name+"' AND column_name <> 'id'") {
		shortAlias = strings.Trim(c, `"`)
	}
	if len(shortAlias) == 0 || len(shortAlias) > 63 || shortAlias == alias {
		t.Fatalf("alias %q is not a shortened name", shortAlias)
	}
	rows := pgCells(t, conn, db, "SELECT id::text, "+pgx.Identifier{shortAlias}.Sanitize()+" FROM "+pgx.Identifier{name}.Sanitize()+" ORDER BY id")
	if !reflect.DeepEqual(rows, []string{`"1","a"`, `"2","b"`}) {
		t.Errorf("rows = %q", rows)
	}
}

// MySQL allows 64 characters in a table name and in an index name; PostgreSQL
// allows 63 bytes in table__index. Such an index is restored under a shortened
// name, and the same name every run.
func TestPostgresLongIndexNames(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	table := strings.Repeat("t", 40)
	idx := strings.Repeat("ix", 20)
	jp := strings.Repeat("あ", 20) // 60 bytes, 20 characters
	e.exec(t,
		"CREATE TABLE `"+table+"` (id INT NOT NULL, a INT, b INT, c INT, PRIMARY KEY (id),"+
			" UNIQUE KEY `"+idx+"` (a), KEY `"+idx+"2` (b), KEY `"+jp+"` (c))",
		"INSERT INTO `"+table+"` VALUES (1, 1, 2, 3)",
	)
	dir := t.TempDir()
	log := e.dumpPostgres(t, dir, datafile.Options{}, db)
	again := t.TempDir()
	e.dumpPostgres(t, again, datafile.Options{}, db)
	schema := naming.SchemaFile(db)
	a, errA := os.ReadFile(filepath.Join(dir, schema))
	b, errB := os.ReadFile(filepath.Join(again, schema))
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if !bytes.Equal(a, b) {
		t.Error("two dumps of the same database differ")
	}
	if !strings.Contains(log, "is named") {
		t.Errorf("no warning about a shortened name:\n%s", log)
	}

	pg.restore(t, dir)
	conn := pg.connect(t)
	got := pgCells(t, conn, db, "SELECT indexname::text FROM pg_indexes WHERE schemaname = current_schema() ORDER BY indexname")
	if len(got) != 4 {
		t.Fatalf("indexes = %q, want 4", got)
	}
	for _, name := range got {
		if n := len(strings.Trim(name, `"`)); n > 63 {
			t.Errorf("index %s is %d bytes", name, n)
		}
	}
	// The short name is kept; the long ones end in a hash of the whole name (a
	// name PostgreSQL cut itself would end in a piece of the name instead).
	short := strconv.Quote(table + "__PRIMARY")
	if !slices.Contains(got, short) {
		t.Errorf("no index %s in %q", short, got)
	}
	hashed := regexp.MustCompile(`_[0-9a-f]{8}"$`)
	n := 0
	for _, name := range got {
		if hashed.MatchString(name) {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d names end in a hash, want 3: %q", n, got)
	}
}

func sortedCopy(s []string) []string { return slices.Sorted(slices.Values(s)) }

// The same data gives the same bytes, and one changed row changes one line.
func TestPostgresDeterministicAndMinimalDiff(t *testing.T) {
	e := newEnv(t)
	if os.Getenv("MYSQLDANCE_TEST_PG_DSN") == "" {
		t.Skip("MYSQLDANCE_TEST_PG_DSN is not set")
	}
	db := postgresFixture(t, e)
	opt := datafile.Options{RowsPerInsert: 2}
	first, second := t.TempDir(), t.TempDir()
	e.dumpPostgres(t, first, opt, db)
	e.dumpPostgres(t, second, opt, db)
	a, b := readFiles(t, first), readFiles(t, second)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("two dumps of the same data differ:\n%q\n%q", a, b)
	}

	e.exec(t, "UPDATE child SET note = 'changed' WHERE id = 2")
	third := t.TempDir()
	e.dumpPostgres(t, third, opt, db)
	c := readFiles(t, third)
	name := naming.DataFile(db, "child")
	for f, content := range a {
		if f == name {
			continue
		}
		if c[f] != content {
			t.Errorf("file %s changed although only child did", f)
		}
	}
	if del, add := lineDiff(a[name], c[name]); del != 1 || add != 1 {
		t.Errorf("one updated row changed %d lines deleted, %d added; want 1 and 1", del, add)
	}
}

func TestPostgresSplitsLargeTable(t *testing.T) {
	e := newEnv(t)
	pg := newPGEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE big (id INT PRIMARY KEY, s VARCHAR(20))")
	var vals []string
	for i := 1; i <= 300; i++ {
		vals = append(vals, fmt.Sprintf("(%d, 'row %d')", i, i))
	}
	e.exec(t, "INSERT INTO big VALUES "+strings.Join(vals, ","))
	dir := t.TempDir()
	e.dumpPostgres(t, dir, datafile.Options{RowsPerInsert: 20, RowsPerFile: 50}, db)
	if n := len(sqlFiles(t, dir)); n < 4 {
		t.Fatalf("got %d files, want the table split into several", n)
	}
	pg.restore(t, dir)
	if got := pgCells(t, pg.connect(t), db, "SELECT count(*)::text, sum(id)::text FROM big"); !reflect.DeepEqual(got, []string{`"300","45150"`}) {
		t.Errorf("restored %q", got)
	}
}

// A dump into a directory that has the constraints file of an earlier
// PostgreSQL dump removes it when the target is MySQL again.
func TestPostgresThenMySQLDumpRemovesTheConstraintsFile(t *testing.T) {
	e := newEnv(t)
	db := postgresFixture(t, e)
	dir := t.TempDir()
	e.dumpPostgres(t, dir, datafile.Options{}, db)
	if _, err := os.Stat(filepath.Join(dir, naming.ConstraintsFile(db))); err != nil {
		t.Fatal(err)
	}
	e.dump(t, dir, db)
	if _, err := os.Stat(filepath.Join(dir, naming.ConstraintsFile(db))); !os.IsNotExist(err) {
		t.Errorf("the constraints file of the PostgreSQL dump is still there: %v", err)
	}
}

// What PostgreSQL cannot hold stops the dump with the table and column named,
// and leaves no file behind.
func TestPostgresRefusesValuesItCannotHold(t *testing.T) {
	cases := []struct {
		name, create string
		insert       []string
		want         string
	}{
		{"boolean 2", "CREATE TABLE t (id INT PRIMARY KEY, b TINYINT(1))",
			[]string{"INSERT INTO t VALUES (1, 2)"}, "`b`"},
		{"NUL in text", "CREATE TABLE t (id INT PRIMARY KEY, s TEXT)",
			[]string{"INSERT INTO t VALUES (1, CONCAT('a', CHAR(0), 'b'))"}, "`s`"},
		{"zero date", "CREATE TABLE t (id INT PRIMARY KEY, d DATE)",
			[]string{"SET SESSION sql_mode = ''", "INSERT INTO t VALUES (1, '0000-00-00')"}, "`d`"},
		{"partial date", "CREATE TABLE t (id INT PRIMARY KEY, d DATETIME)",
			[]string{"SET SESSION sql_mode = ''", "INSERT INTO t VALUES (1, '2024-00-10 01:02:03')"}, "`d`"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			db := uniqueName(t)
			e.createDB(t, db)
			e.exec(t, c.create)
			e.exec(t, c.insert...)
			dir := t.TempDir()
			err := Run(context.Background(), Options{Source: e.cfg, DBs: []string{db}, OutDir: dir, Writer: writer.NewPostgres(datafile.Options{})})
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "`t`") {
				t.Fatalf("Run = %v, want an error naming table `t` and column %s", err, c.want)
			}
			if got := sqlFiles(t, dir); len(got) != 0 {
				t.Errorf("files left behind: %v", got)
			}
		})
	}
}

// The boolean rule depends on COLUMN_TYPE keeping tinyint(1); a TINYINT with
// another display width is a smallint.
func TestPostgresBooleanRuleOnThisServer(t *testing.T) {
	e := newEnv(t)
	db := uniqueName(t)
	e.createDB(t, db)
	e.exec(t, "CREATE TABLE t (id INT PRIMARY KEY, a BOOLEAN, b BOOL, c TINYINT(1), d TINYINT(1) UNSIGNED, e TINYINT(2), f TINYINT(4), g TINYINT)")
	dir := t.TempDir()
	e.dumpPostgres(t, dir, datafile.Options{}, db)
	schema := readFiles(t, dir)[naming.SchemaFile(db)]
	for _, want := range []string{`"a" boolean`, `"b" boolean`, `"c" boolean`, `"d" smallint`,
		`"e" smallint`, `"f" smallint`, `"g" smallint`} {
		if !strings.Contains(schema, want) {
			t.Errorf("schema lacks %s:\n%s", want, schema)
		}
	}
}
