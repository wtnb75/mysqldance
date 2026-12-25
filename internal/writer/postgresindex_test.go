package writer

import (
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// prefixSchema is a table "t" with the columns cols and one index "k" over parts.
func prefixSchema(unique bool, cols []source.ColumnDef, parts ...source.IndexPart) Schema {
	info := source.TableInfo{Name: "t"}
	for _, c := range cols {
		info.Columns = append(info.Columns, sqlvalue.Column{Name: c.Name})
	}
	return Schema{
		DB:     "d",
		Tables: []source.TableInfo{info},
		Defs: map[string]source.TableDef{"t": {
			Columns: cols,
			Indexes: []source.IndexDef{{Name: "k", Unique: unique, Kind: "BTREE", Parts: parts}},
		}},
	}
}

func textCol(name, typ, charset string) source.ColumnDef {
	dataType, _, _ := strings.Cut(typ, "(")
	return source.ColumnDef{Name: name, Type: typ, DataType: dataType, CharacterSet: charset}
}

func nullableCol(c source.ColumnDef) source.ColumnDef {
	c.Nullable = true
	return c
}

func prefixPart(col string, n int) source.IndexPart {
	return source.IndexPart{Column: col, Prefix: true, PrefixLen: n}
}

func TestPostgresPrefixIndex(t *testing.T) {
	body := textCol("body", "longtext", "utf8mb4")
	raw := textCol("raw", "longblob", "")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	a := textCol("a", "text", "ascii")
	b := textCol("b", "text", "ascii")
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }
	desc := func(p source.IndexPart) source.IndexPart { p.Desc = true; return p }

	for _, tc := range []struct {
		name   string
		unique bool
		cols   []source.ColumnDef
		parts  []source.IndexPart
		// want is the CREATE statement, or empty if the index is not output.
		want, warn string
	}{
		{name: "single non-unique", cols: []source.ColumnDef{body}, parts: []source.IndexPart{prefixPart("body", 100)},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("body");`, warn: "hash index"},
		{name: "single non-unique of any length", cols: []source.ColumnDef{raw}, parts: []source.IndexPart{prefixPart("raw", 3072)},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("raw");`, warn: "hash index"},
		{name: "hash takes no order", cols: []source.ColumnDef{body}, parts: []source.IndexPart{desc(prefixPart("body", 100))},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("body");`, warn: "hash index"},
		{name: "unique text", unique: true, cols: []source.ColumnDef{body}, parts: []source.IndexPart{prefixPart("body", 673)},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" (left("body", 673));`, warn: `left("body", 673)`},
		{name: "unique text over the limit", unique: true, cols: []source.ColumnDef{body}, parts: []source.IndexPart{prefixPart("body", 674)},
			warn: "is not output"},
		{name: "unique bytes", unique: true, cols: []source.ColumnDef{raw}, parts: []source.IndexPart{desc(prefixPart("raw", 2692))},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" (substring("raw" FROM 1 FOR 2692) DESC);`, warn: "substring"},
		{name: "unique bytes over the limit", unique: true, cols: []source.ColumnDef{raw}, parts: []source.IndexPart{prefixPart("raw", 2693)},
			warn: "is not output"},
		{name: "unique ascii at the limit", unique: true, cols: []source.ColumnDef{a}, parts: []source.IndexPart{prefixPart("a", 2692)},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" (left("a", 2692));`, warn: "left"},
		// PostgreSQL holds UTF-8: a latin1 character can take 3 bytes there.
		{name: "unique latin1 at the limit", unique: true, cols: []source.ColumnDef{textCol("body", "text", "latin1")},
			parts: []source.IndexPart{prefixPart("body", 897)},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" (left("body", 897));`, warn: "left"},
		{name: "unique latin1 over the limit", unique: true, cols: []source.ColumnDef{textCol("body", "text", "latin1")},
			parts: []source.IndexPart{prefixPart("body", 898)}, warn: "is not output"},

		// Several columns: what each takes in the index, header and alignment
		// included, so two text columns reach 2688 and not 2692.
		{name: "text without a prefix", cols: []source.ColumnDef{a, b},
			parts: []source.IndexPart{part("a"), prefixPart("b", 1)}, warn: "column `a` has no size limit"},
		{name: "two prefixes at the limit", cols: []source.ColumnDef{a, b},
			parts: []source.IndexPart{prefixPart("a", 1344), desc(prefixPart("b", 1344))},
			want:  `CREATE INDEX "t__k" ON "t" (left("a", 1344), left("b", 1344) DESC);`, warn: "left"},
		{name: "two prefixes over the limit", cols: []source.ColumnDef{a, b},
			parts: []source.IndexPart{prefixPart("a", 1345), prefixPart("b", 1344)}, warn: "is not output"},
		{name: "unique two prefixes over the limit", unique: true, cols: []source.ColumnDef{a, b},
			parts: []source.IndexPart{prefixPart("a", 1345), prefixPart("b", 1344)}, warn: "uniqueness is not enforced"},
		{name: "fixed column and prefix", unique: true, cols: []source.ColumnDef{id, body},
			parts: []source.IndexPart{part("id"), prefixPart("body", 100)},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" ("id", left("body", 100));`, warn: "left"},
		{name: "varchar and prefix", cols: []source.ColumnDef{textCol("v", "varchar(500)", "utf8mb4"), a},
			parts: []source.IndexPart{part("v"), prefixPart("a", 684)},
			want:  `CREATE INDEX "t__k" ON "t" ("v", left("a", 684));`, warn: "left"},
		{name: "varchar and prefix over the limit", cols: []source.ColumnDef{textCol("v", "varchar(500)", "utf8mb4"), a},
			parts: []source.IndexPart{part("v"), prefixPart("a", 689)}, warn: "is not output"},
		// A NULL adds a bitmap to the header of the index row.
		{name: "nullable column", cols: []source.ColumnDef{a, nullableCol(id)},
			parts: []source.IndexPart{prefixPart("a", 2684), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" (left("a", 2684), "id");`, warn: "left"},
		{name: "nullable column over the limit", cols: []source.ColumnDef{a, nullableCol(id)},
			parts: []source.IndexPart{prefixPart("a", 2685), part("id")}, warn: "is not output"},
		{name: "enum and prefix", cols: []source.ColumnDef{textCol("e", "enum('x','y')", "utf8mb4"), a},
			parts: []source.IndexPart{part("e"), prefixPart("a", 100)},
			want:  `CREATE INDEX "t__k" ON "t" ("e", left("a", 100));`, warn: "left"},
		// An enum takes its longest member, not the whole list.
		{name: "enum of many members and prefix", unique: true,
			cols:  []source.ColumnDef{textCol("e", "enum("+strings.Repeat("'aaaaaaaaaaaaaaaaaaaa',", 199)+"'b')", "ascii"), a},
			parts: []source.IndexPart{part("e"), prefixPart("a", 2000)},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" ("e", left("a", 2000));`, warn: "left"},
		{name: "blob without a prefix", cols: []source.ColumnDef{raw, a},
			parts: []source.IndexPart{part("raw"), prefixPart("a", 1)}, warn: "column `raw` has no size limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaText(t, prefixSchema(tc.unique, tc.cols, tc.parts...))
			switch {
			case tc.want == "" && strings.Contains(got, "INDEX"):
				t.Errorf("the index is output:\n%s", got)
			case tc.want != "" && !strings.Contains(got, tc.want+"\n"):
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if !containsAny(warns, "index `k` covers a column prefix") || !containsAny(warns, tc.warn) {
				t.Errorf("warnings = %q, want one with %q", warns, tc.warn)
			}
		})
	}
}

// A non-unique index without a prefix whose whole columns are not certain to
// fit a PostgreSQL btree row changes shape (B-291): one column becomes a hash
// index, several columns a btree on the leading columns that fit, and several
// whose first column does not fit a hash index on the first column. An index
// that always fits is unchanged and gets no warning.
func TestPostgresWholeIndex(t *testing.T) {
	v673 := textCol("v", "varchar(673)", "utf8mb4")
	v700 := textCol("v", "varchar(700)", "utf8mb4")
	body := textCol("body", "longtext", "utf8mb4")
	raw := textCol("raw", "longblob", "")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }
	desc := func(p source.IndexPart) source.IndexPart { p.Desc = true; return p }

	for _, tc := range []struct {
		name  string
		cols  []source.ColumnDef
		parts []source.IndexPart
		want  string
		warn  string
	}{
		{name: "single fits", cols: []source.ColumnDef{v673}, parts: []source.IndexPart{part("v")},
			want: `CREATE INDEX "t__k" ON "t" ("v");`},
		{name: "several fit", cols: []source.ColumnDef{textCol("v", "varchar(670)", "utf8mb4"), id}, parts: []source.IndexPart{part("v"), desc(part("id"))},
			want: `CREATE INDEX "t__k" ON "t" ("v", "id" DESC);`},
		{name: "single varchar over the limit", cols: []source.ColumnDef{v700}, parts: []source.IndexPart{part("v")},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("v");`, warn: "hash index"},
		{name: "single text", cols: []source.ColumnDef{body}, parts: []source.IndexPart{part("body")},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("body");`, warn: "hash index"},
		{name: "single blob takes no order", cols: []source.ColumnDef{raw}, parts: []source.IndexPart{desc(part("raw"))},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("raw");`, warn: "hash index"},
		{name: "varbinary over the limit", cols: []source.ColumnDef{textCol("v", "varbinary(2693)", "")}, parts: []source.IndexPart{part("v")},
			want: `CREATE INDEX "t__k" ON "t" USING hash ("v");`, warn: "hash index"},
		{name: "several, leading columns fit",
			cols:  []source.ColumnDef{textCol("v", "varchar(500)", "utf8mb4"), textCol("w", "varchar(500)", "utf8mb4")},
			parts: []source.IndexPart{part("v"), desc(part("w"))},
			want:  `CREATE INDEX "t__k" ON "t" ("v");`, warn: "btree on"},
		{name: "several, leading int then text", cols: []source.ColumnDef{id, body},
			parts: []source.IndexPart{part("id"), part("body")},
			want:  `CREATE INDEX "t__k" ON "t" ("id");`, warn: "btree on"},
		{name: "several, first column over the limit", cols: []source.ColumnDef{v700, id},
			parts: []source.IndexPart{part("v"), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" USING hash ("v");`, warn: "hash index"},
		{name: "several, first column without a limit", cols: []source.ColumnDef{body, id},
			parts: []source.IndexPart{part("body"), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" USING hash ("body");`, warn: "hash index"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaText(t, prefixSchema(false, tc.cols, tc.parts...))
			if !strings.Contains(got, tc.want+"\n") {
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if tc.warn == "" {
				if len(warns) != 0 {
					t.Errorf("warnings = %q, want none", warns)
				}
				return
			}
			if !containsAny(warns, tc.warn) {
				t.Errorf("warnings = %q, want one with %q", warns, tc.warn)
			}
		})
	}
}

// A unique index without a prefix whose whole columns are not certain to fit a
// btree row keeps its output and warns that a large value can stop the restore
// (B-291). A unique index that always fits is unchanged and quiet.
func TestPostgresWholeUniqueIndexWarns(t *testing.T) {
	v673 := textCol("v", "varchar(673)", "utf8mb4")
	v700 := textCol("v", "varchar(700)", "utf8mb4")
	body := textCol("body", "longtext", "utf8mb4")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }

	for _, tc := range []struct {
		name  string
		cols  []source.ColumnDef
		parts []source.IndexPart
		want  string
		warn  string
	}{
		{name: "fits", cols: []source.ColumnDef{v673}, parts: []source.IndexPart{part("v")},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" ("v");`},
		{name: "over the limit", cols: []source.ColumnDef{v700}, parts: []source.IndexPart{part("v")},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" ("v");`, warn: "can stop the restore"},
		{name: "text", cols: []source.ColumnDef{body}, parts: []source.IndexPart{part("body")},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" ("body");`, warn: "can stop the restore"},
		{name: "several over the limit", cols: []source.ColumnDef{v700, id},
			parts: []source.IndexPart{part("v"), part("id")},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" ("v", "id");`, warn: "can stop the restore"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaText(t, prefixSchema(true, tc.cols, tc.parts...))
			if !strings.Contains(got, tc.want+"\n") {
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if tc.warn == "" {
				if len(warns) != 0 {
					t.Errorf("warnings = %q, want none", warns)
				}
				return
			}
			if !containsAny(warns, tc.warn) {
				t.Errorf("warnings = %q, want one with %q", warns, tc.warn)
			}
		})
	}
}

// A primary key without a prefix whose whole columns are not certain to fit a
// btree row keeps its output and warns that a large value can stop the restore
// (B-291).
func TestPostgresWholePrimaryKeyWarns(t *testing.T) {
	v673 := textCol("v", "varchar(673)", "utf8mb4")
	v700 := textCol("v", "varchar(700)", "utf8mb4")
	body := textCol("body", "longtext", "utf8mb4")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }
	primary := func(cols []source.ColumnDef, parts ...source.IndexPart) Schema {
		s := prefixSchema(true, cols, parts...)
		d := s.Defs["t"]
		d.Indexes = []source.IndexDef{{Name: "PRIMARY", Unique: true, Kind: "BTREE", Parts: parts}}
		s.Defs["t"] = d
		return s
	}

	for _, tc := range []struct {
		name  string
		cols  []source.ColumnDef
		parts []source.IndexPart
		want  string
		warn  string
	}{
		{name: "fits", cols: []source.ColumnDef{v673}, parts: []source.IndexPart{part("v")},
			want: `CONSTRAINT "t__PRIMARY" PRIMARY KEY ("v")`},
		{name: "over the limit", cols: []source.ColumnDef{v700}, parts: []source.IndexPart{part("v")},
			want: `CONSTRAINT "t__PRIMARY" PRIMARY KEY ("v")`, warn: "can stop the restore"},
		{name: "text", cols: []source.ColumnDef{body}, parts: []source.IndexPart{part("body")},
			want: `CONSTRAINT "t__PRIMARY" PRIMARY KEY ("body")`, warn: "can stop the restore"},
		{name: "several over the limit", cols: []source.ColumnDef{v700, id},
			parts: []source.IndexPart{part("v"), part("id")},
			want:  `CONSTRAINT "t__PRIMARY" PRIMARY KEY ("v", "id")`, warn: "can stop the restore"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaText(t, primary(tc.cols, tc.parts...))
			if !strings.Contains(got, tc.want) {
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if tc.warn == "" {
				if len(warns) != 0 {
					t.Errorf("warnings = %q, want none", warns)
				}
				return
			}
			if !containsAny(warns, tc.warn) {
				t.Errorf("warnings = %q, want one with %q", warns, tc.warn)
			}
		})
	}
}

// --target cockroachdb does not change an index without a prefix that may not
// fit a PostgreSQL btree row: no hash index and no warning (B-291, B-296).
func TestCockroachDBWholeIndexUnchanged(t *testing.T) {
	v700 := textCol("v", "varchar(700)", "utf8mb4")
	body := textCol("body", "longtext", "utf8mb4")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }

	for _, tc := range []struct {
		name   string
		unique bool
		cols   []source.ColumnDef
		parts  []source.IndexPart
		want   string
	}{
		{name: "single over the limit", cols: []source.ColumnDef{v700}, parts: []source.IndexPart{part("v")},
			want: `CREATE INDEX "t__k" ON "t" ("v");`},
		{name: "several with text", cols: []source.ColumnDef{body, id},
			parts: []source.IndexPart{part("body"), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" ("body", "id");`},
		{name: "unique over the limit", unique: true, cols: []source.ColumnDef{v700},
			parts: []source.IndexPart{part("v")},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" ("v");`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaTextWith(t, NewCockroachDB(datafile.Options{}), prefixSchema(tc.unique, tc.cols, tc.parts...))
			if !strings.Contains(got, tc.want+"\n") {
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if strings.Contains(got, "hash") {
				t.Errorf("cockroachdb index uses hash:\n%s", got)
			}
			if len(warns) != 0 {
				t.Errorf("warnings = %q, want none", warns)
			}
		})
	}
}

// A primary key prefix is written on the whole column as before, as B-251 had
// it. The primary key that may not fit warns that the restore can stop; one
// that fits does not (B-291). The index without a prefix on the long column
// becomes a hash index (B-291).
func TestPostgresPrefixLeavesOtherIndexes(t *testing.T) {
	body := textCol("body", "longtext", "utf8mb4")
	s := prefixSchema(false, []source.ColumnDef{body}, source.IndexPart{Column: "body"})
	d := s.Defs["t"]
	d.Indexes = append([]source.IndexDef{{Name: "PRIMARY", Unique: true, Kind: "BTREE",
		Parts: []source.IndexPart{prefixPart("body", 100)}}}, d.Indexes...)
	s.Defs["t"] = d
	got, warns := writeSchemaText(t, s)
	for _, want := range []string{`CONSTRAINT "t__PRIMARY" PRIMARY KEY ("body")`, `CREATE INDEX "t__k" ON "t" USING hash ("body");`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if !containsAny(warns, "index `PRIMARY` covers a column prefix; the whole column is indexed") {
		t.Errorf("warnings = %q", warns)
	}
	if !containsAny(warns, "can stop the restore") {
		t.Errorf("warnings = %q, want one about a restore that can stop", warns)
	}

	// A prefixed primary key whose whole column fits keeps the prefix warning
	// and gets no warning about the restore stopping.
	short := textCol("v", "varchar(100)", "utf8mb4")
	s = prefixSchema(false, []source.ColumnDef{short}, source.IndexPart{Column: "v"})
	d = s.Defs["t"]
	d.Indexes = []source.IndexDef{{Name: "PRIMARY", Unique: true, Kind: "BTREE",
		Parts: []source.IndexPart{prefixPart("v", 10)}}}
	s.Defs["t"] = d
	got, warns = writeSchemaText(t, s)
	if !strings.Contains(got, `CONSTRAINT "t__PRIMARY" PRIMARY KEY ("v")`) {
		t.Errorf("no primary key in:\n%s", got)
	}
	if !containsAny(warns, "index `PRIMARY` covers a column prefix; the whole column is indexed") {
		t.Errorf("warnings = %q", warns)
	}
	if containsAny(warns, "can stop the restore") {
		t.Errorf("warnings = %q, want none about the restore stopping", warns)
	}
}

// An index that is not output does not take its name.
func TestPostgresDroppedPrefixIndexTakesNoName(t *testing.T) {
	long := strings.Repeat("i", 70)
	s := prefixSchema(true, []source.ColumnDef{textCol("body", "longtext", "utf8mb4")}, prefixPart("body", 700))
	s.Defs["t"].Indexes[0].Name = long
	_, warns := writeSchemaText(t, s)
	if containsAny(warns, "is named") {
		t.Errorf("a name is reported for an index that is not output: %q", warns)
	}
}

// The bound of a column that has no prefix, by the PostgreSQL type it becomes.
func TestPostgresIndexValueSize(t *testing.T) {
	for _, tc := range []struct {
		typ, dataType, charset string
		want                   int
		unbounded              bool
	}{
		{typ: "tinyint(1)", dataType: "tinyint", want: 4},
		{typ: "int", dataType: "int", want: 4},
		{typ: "int unsigned", dataType: "int", want: 12},
		{typ: "bigint", dataType: "bigint", want: 12},
		{typ: "bigint unsigned", dataType: "bigint", want: 20},
		{typ: "decimal(65,30)", dataType: "decimal", want: 44},
		{typ: "double", dataType: "double", want: 12},
		{typ: "date", dataType: "date", want: 4},
		{typ: "datetime(6)", dataType: "datetime", want: 12},
		{typ: "timestamp", dataType: "timestamp", want: 12},
		{typ: "time(3)", dataType: "time", want: 20},
		{typ: "bit(64)", dataType: "bit", want: 16},
		{typ: "char(10)", dataType: "char", charset: "utf8mb4", want: 44},
		{typ: "char(0)", dataType: "char", charset: "utf8mb4", want: 4},
		{typ: "varbinary(100)", dataType: "varbinary", want: 104},
		{typ: "set('a','b')", dataType: "set", want: 16},
		// The longest member, in characters of the column's character set.
		{typ: "enum('a','bbbbbbbb')", dataType: "enum", charset: "utf8mb4", want: 36},
		{typ: "enum('','x')", dataType: "enum", charset: "ascii", want: 8},
		// A quote is doubled and a comma can be part of a member: not split there.
		{typ: "enum('aaaa'',''bbbb','c')", dataType: "enum", charset: "ascii", want: 20},
		{typ: "text", dataType: "text", unbounded: true},
		{typ: "blob", dataType: "blob", unbounded: true},
		{typ: "json", dataType: "json", unbounded: true},
	} {
		c := source.ColumnDef{Name: "c", Type: tc.typ, DataType: tc.dataType, CharacterSet: tc.charset}
		typ, _, err := pgColumnType(c)
		if err != nil {
			t.Fatal(err)
		}
		got, bounded := pgIndexValueSize(c, typ, source.IndexPart{Column: "c"})
		if bounded == tc.unbounded || got != tc.want {
			t.Errorf("%s: size = %d, bounded = %v; want %d, %v", tc.typ, got, bounded, tc.want, !tc.unbounded)
		}
	}
}

// A non-unique prefix index whose whole columns always fit a btree row is a
// btree over the whole columns. Otherwise it is converted as before.
func TestPostgresPrefixWholeColumnIndex(t *testing.T) {
	name := textCol("name", "varchar(100)", "utf8mb4")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }
	desc := func(p source.IndexPart) source.IndexPart { p.Desc = true; return p }
	one := func(typ, charset string) []source.ColumnDef { return []source.ColumnDef{textCol("v", typ, charset)} }
	v := []source.IndexPart{prefixPart("v", 10)}
	const (
		btree = `CREATE INDEX "t__k" ON "t" ("v");`
		hash  = `CREATE INDEX "t__k" ON "t" USING hash ("v");`
		whole = "btree on the whole"
	)

	for _, tc := range []struct {
		name       string
		unique     bool
		cols       []source.ColumnDef
		parts      []source.IndexPart
		want, warn string
	}{
		{name: "short varchar", cols: []source.ColumnDef{name}, parts: []source.IndexPart{prefixPart("name", 10)},
			want: `CREATE INDEX "t__k" ON "t" ("name");`, warn: whole},
		{name: "descending", cols: []source.ColumnDef{name}, parts: []source.IndexPart{desc(prefixPart("name", 10))},
			want: `CREATE INDEX "t__k" ON "t" ("name" DESC);`, warn: whole},
		{name: "ascii at the limit", cols: one("varchar(2692)", "ascii"), parts: v, want: btree, warn: whole},
		{name: "ascii over the limit", cols: one("varchar(2693)", "ascii"), parts: v, want: hash, warn: "hash index"},
		{name: "utf8mb4 at the limit", cols: one("varchar(673)", "utf8mb4"), parts: v, want: btree, warn: whole},
		{name: "utf8mb4 over the limit", cols: one("varchar(674)", "utf8mb4"), parts: v, want: hash, warn: "hash index"},
		{name: "varbinary at the limit", cols: one("varbinary(2692)", ""), parts: v, want: btree, warn: whole},
		{name: "varbinary over the limit", cols: one("varbinary(2693)", ""), parts: v, want: hash, warn: "hash index"},
		{name: "text", cols: one("text", "ascii"), parts: v, want: hash, warn: "hash index"},
		{name: "tinytext", cols: one("tinytext", "ascii"), parts: v, want: hash, warn: "hash index"},
		{name: "tinyblob", cols: one("tinyblob", ""), parts: v, want: hash, warn: "hash index"},

		{name: "several columns", cols: []source.ColumnDef{name, textCol("v", "char(20)", "utf8mb4"), id},
			parts: []source.IndexPart{prefixPart("name", 10), desc(prefixPart("v", 5)), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" ("name", "v" DESC, "id");`, warn: whole},
		{name: "nullable at the limit", cols: []source.ColumnDef{textCol("v", "varchar(2684)", "ascii"), nullableCol(id)},
			parts: []source.IndexPart{prefixPart("v", 10), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" ("v", "id");`, warn: whole},
		{name: "nullable over the limit", cols: []source.ColumnDef{textCol("v", "varchar(2685)", "ascii"), nullableCol(id)},
			parts: []source.IndexPart{prefixPart("v", 10), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" (left("v", 10), "id");`, warn: "left"},
		{name: "only the prefixes fit", cols: []source.ColumnDef{name, textCol("v", "text", "ascii")},
			parts: []source.IndexPart{prefixPart("name", 10), prefixPart("v", 10)},
			want:  `CREATE INDEX "t__k" ON "t" (left("name", 10), left("v", 10));`, warn: "left"},

		{name: "unique", unique: true, cols: []source.ColumnDef{name}, parts: []source.IndexPart{prefixPart("name", 10)},
			want: `CREATE UNIQUE INDEX "t__k" ON "t" (left("name", 10));`, warn: "left"},
		{name: "unique several columns", unique: true, cols: []source.ColumnDef{name, id},
			parts: []source.IndexPart{prefixPart("name", 10), part("id")},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" (left("name", 10), "id");`, warn: "left"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaText(t, prefixSchema(tc.unique, tc.cols, tc.parts...))
			if !strings.Contains(got, tc.want+"\n") {
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if !containsAny(warns, "index `k` covers a column prefix") || !containsAny(warns, tc.warn) {
				t.Errorf("warnings = %q, want one with %q", warns, tc.warn)
			}
		})
	}
}

// --target cockroachdb never uses hash or expression indexes for a non-unique
// prefix index: it is an ordinary index over the whole columns. Unique and
// primary keys are written as for --target postgres.
func TestCockroachDBPrefixIndex(t *testing.T) {
	body := textCol("body", "longtext", "utf8mb4")
	raw := textCol("raw", "longblob", "")
	a := textCol("a", "text", "ascii")
	b := textCol("b", "text", "ascii")
	long := textCol("v", "varchar(674)", "utf8mb4")
	id := source.ColumnDef{Name: "id", Type: "int", DataType: "int"}
	part := func(col string) source.IndexPart { return source.IndexPart{Column: col} }
	desc := func(p source.IndexPart) source.IndexPart { p.Desc = true; return p }
	const whole = "btree on the whole"

	for _, tc := range []struct {
		name   string
		unique bool
		cols   []source.ColumnDef
		parts  []source.IndexPart
		want   string
		warn   string
	}{
		{name: "single text", cols: []source.ColumnDef{body}, parts: []source.IndexPart{prefixPart("body", 100)},
			want: `CREATE INDEX "t__k" ON "t" ("body");`, warn: whole},
		{name: "single blob", cols: []source.ColumnDef{raw}, parts: []source.IndexPart{prefixPart("raw", 100)},
			want: `CREATE INDEX "t__k" ON "t" ("raw");`, warn: whole},
		{name: "descending", cols: []source.ColumnDef{body}, parts: []source.IndexPart{desc(prefixPart("body", 100))},
			want: `CREATE INDEX "t__k" ON "t" ("body" DESC);`, warn: whole},
		{name: "long varchar", cols: []source.ColumnDef{long}, parts: []source.IndexPart{prefixPart("v", 10)},
			want: `CREATE INDEX "t__k" ON "t" ("v");`, warn: whole},
		{name: "several columns", cols: []source.ColumnDef{a, b, id},
			parts: []source.IndexPart{prefixPart("a", 10), desc(prefixPart("b", 10)), part("id")},
			want:  `CREATE INDEX "t__k" ON "t" ("a", "b" DESC, "id");`, warn: whole},
		{name: "unique text", unique: true, cols: []source.ColumnDef{body},
			parts: []source.IndexPart{prefixPart("body", 673)},
			want:  `CREATE UNIQUE INDEX "t__k" ON "t" (left("body", 673));`, warn: "left"},
		{name: "unique text over the limit", unique: true, cols: []source.ColumnDef{body},
			parts: []source.IndexPart{prefixPart("body", 674)}, warn: "is not output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warns := writeSchemaTextWith(t, NewCockroachDB(datafile.Options{}), prefixSchema(tc.unique, tc.cols, tc.parts...))
			if tc.want != "" && !strings.Contains(got, tc.want+"\n") {
				t.Errorf("no %q in:\n%s", tc.want, got)
			}
			if tc.want == "" && strings.Contains(got, "INDEX") {
				t.Errorf("the index is output:\n%s", got)
			}
			if strings.Contains(got, "hash") || strings.Contains(got, "left(") && !tc.unique {
				t.Errorf("non-unique index uses hash or an expression:\n%s", got)
			}
			if !containsAny(warns, tc.warn) {
				t.Errorf("warnings = %q, want one with %q", warns, tc.warn)
			}
		})
	}

	// The primary key is the same as --target postgres: the whole column,
	// with the prefix warning it already has.
	s := prefixSchema(false, []source.ColumnDef{body}, source.IndexPart{Column: "body"})
	d := s.Defs["t"]
	d.Indexes = append([]source.IndexDef{{Name: "PRIMARY", Unique: true, Kind: "BTREE",
		Parts: []source.IndexPart{prefixPart("body", 100)}}}, d.Indexes...)
	s.Defs["t"] = d
	got, warns := writeSchemaTextWith(t, NewCockroachDB(datafile.Options{}), s)
	if !strings.Contains(got, `CONSTRAINT "t__PRIMARY" PRIMARY KEY ("body")`) {
		t.Errorf("primary key is not on the whole column:\n%s", got)
	}
	if !containsAny(warns, "index `PRIMARY` covers a column prefix; the whole column is indexed") {
		t.Errorf("warnings = %q", warns)
	}
}
