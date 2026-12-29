package writer

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"mysqldance/internal/datafile"
	"mysqldance/internal/mask"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
)

// The JSON Lines writer must be a Writer and a JSONLWriter, and build its
// schema from the table definitions.
var (
	_ Writer      = (*JSONL)(nil)
	_ JSONLWriter = (*JSONL)(nil)
	_ Marked      = (*JSONL)(nil)
)

func TestJSONLNeedsDefs(t *testing.T) {
	if !NewJSONL(datafile.Options{}).NeedsDefs() {
		t.Error("the JSON Lines writer builds schema.json from the table definitions")
	}
}

// jsonlTable is a table with one column of each representation, and its
// definition as the catalog gives it.
func jsonlTable() (source.TableInfo, source.TableDef) {
	cols := []sqlvalue.Column{
		{Name: "id", TypeName: "INT"},
		{Name: "u", TypeName: "UNSIGNED BIGINT"},
		{Name: "d", TypeName: "DECIMAL"},
		{Name: "b", TypeName: "BLOB"},
		{Name: "f", TypeName: "DOUBLE"},
		{Name: "s", TypeName: "VARCHAR", CharacterSet: "utf8mb4"},
		{Name: "dt", TypeName: "DATETIME"},
		{Name: "bits", TypeName: "BIT"},
		{Name: "y", TypeName: "YEAR"},
	}
	defs := []source.ColumnDef{
		{Name: "id", Type: "int", DataType: "int"},
		{Name: "u", Type: "bigint unsigned", DataType: "bigint"},
		{Name: "d", Type: "decimal(65,30)", DataType: "decimal"},
		{Name: "b", Type: "blob", DataType: "blob", Nullable: true},
		{Name: "f", Type: "double", DataType: "double", Nullable: true},
		{Name: "s", Type: "varchar(100)", DataType: "varchar", CharacterSet: "utf8mb4", Nullable: true},
		{Name: "dt", Type: "datetime(6)", DataType: "datetime", Nullable: true},
		{Name: "bits", Type: "bit(8)", DataType: "bit", Nullable: true},
		{Name: "y", Type: "year", DataType: "year", Nullable: true},
	}
	def := source.TableDef{Columns: defs}
	return source.TableInfo{Name: "t", Columns: cols, OrderBy: []string{"id"}, Def: &def}, def
}

func jsonlValueRow() []sqlvalue.Value {
	return []sqlvalue.Value{
		sqlvalue.NewValue("INT", []byte("1"), false),
		sqlvalue.NewValue("UNSIGNED BIGINT", []byte("18446744073709551615"), false),
		sqlvalue.NewValue("DECIMAL", []byte("12345678901234567890.1234567890"), false),
		sqlvalue.NewValue("BLOB", []byte{0xde, 0xad, 0xbe, 0xef}, false),
		sqlvalue.NewValue("DOUBLE", []byte("-0"), false),
		sqlvalue.NewValue("VARCHAR", []byte("a\"b\\c\n\t\x01日本"), false),
		sqlvalue.NewValue("DATETIME", []byte("2024-01-02 03:04:05.000000"), false),
		sqlvalue.NewValue("BIT", []byte{0x05}, false),
		sqlvalue.NewValue("YEAR", []byte("2024"), false),
	}
}

func jsonlNullRow() []sqlvalue.Value {
	return []sqlvalue.Value{
		sqlvalue.NewValue("INT", []byte("2"), false),
		sqlvalue.NewValue("UNSIGNED BIGINT", []byte("0"), false),
		sqlvalue.NewValue("DECIMAL", []byte("0.00"), false),
		sqlvalue.NewValue("BLOB", nil, true),
		sqlvalue.NewValue("DOUBLE", nil, true),
		sqlvalue.NewValue("VARCHAR", nil, true),
		sqlvalue.NewValue("DATETIME", nil, true),
		sqlvalue.NewValue("BIT", nil, true),
		sqlvalue.NewValue("YEAR", nil, true),
	}
}

func jsonlEmptyRow() []sqlvalue.Value {
	row := jsonlNullRow()
	row[0] = sqlvalue.NewValue("INT", []byte("3"), false)
	row[3] = sqlvalue.NewValue("BLOB", []byte{}, false)
	row[4] = sqlvalue.NewValue("DOUBLE", []byte("1.5"), false)
	row[5] = sqlvalue.NewValue("VARCHAR", []byte{}, false)
	return row
}

// schema.json names every column, in column order, with its MySQL type, NULL
// allowance, character set and the JSON representation of its values.
func TestJSONLSchemaListsColumnTypesAndFormats(t *testing.T) {
	tab, def := jsonlTable()
	sc := Schema{DB: "d", Tables: []source.TableInfo{tab}, Defs: map[string]source.TableDef{"t": def}}
	var out bytes.Buffer
	if err := NewJSONL(datafile.Options{}).WriteSchema(&out, sc); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Database string            `json:"database"`
		Format   string            `json:"format"`
		Formats  map[string]string `json:"formats"`
		Null     string            `json:"null"`
		Text     string            `json:"text"`
		Tables   []struct {
			Name    string `json:"name"`
			Columns []struct {
				Name     string `json:"name"`
				Type     string `json:"type"`
				Nullable bool   `json:"nullable"`
				Charset  string `json:"charset"`
				Format   string `json:"format"`
			} `json:"columns"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("schema.json is not JSON: %v\n%s", err, out.Bytes())
	}
	if doc.Database != "d" || doc.Format != "mysqldance-jsonl-1" {
		t.Errorf("database = %q, format = %q", doc.Database, doc.Format)
	}
	for _, f := range []string{"number", "decimal-string", "hex-string", "string", "date-time"} {
		if doc.Formats[f] == "" {
			t.Errorf("formats has no %q: %v", f, doc.Formats)
		}
	}
	if !strings.Contains(doc.Null, `""`) {
		t.Errorf("the null note does not tell NULL from an empty string: %q", doc.Null)
	}
	if len(doc.Tables) != 1 || len(doc.Tables[0].Columns) != 9 {
		t.Fatalf("tables = %+v", doc.Tables)
	}
	wantFormat := map[string]string{
		"id": "number", "u": "decimal-string", "d": "decimal-string", "b": "hex-string",
		"f": "number", "s": "string", "dt": "date-time", "bits": "decimal-string", "y": "number",
	}
	for i, col := range doc.Tables[0].Columns {
		if col.Name != def.Columns[i].Name {
			t.Errorf("column %d = %q, want %q", i, col.Name, def.Columns[i].Name)
		}
		if col.Type != def.Columns[i].Type {
			t.Errorf("column %s type = %q, want %q", col.Name, col.Type, def.Columns[i].Type)
		}
		if col.Nullable != def.Columns[i].Nullable {
			t.Errorf("column %s nullable = %v, want %v", col.Name, col.Nullable, def.Columns[i].Nullable)
		}
		if col.Charset != def.Columns[i].CharacterSet {
			t.Errorf("column %s charset = %q, want %q", col.Name, col.Charset, def.Columns[i].CharacterSet)
		}
		if col.Format != wantFormat[col.Name] {
			t.Errorf("column %s format = %q, want %q", col.Name, col.Format, wantFormat[col.Name])
		}
	}
	// Two renders are byte-for-byte the same.
	var again bytes.Buffer
	if err := NewJSONL(datafile.Options{}).WriteSchema(&again, sc); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), again.Bytes()) {
		t.Error("schema.json is not deterministic")
	}
	if !bytes.HasSuffix(out.Bytes(), []byte("\n")) {
		t.Error("schema.json does not end with a newline")
	}
}

// One row is one JSON object with the columns in column order: NULL is null and
// an empty string is "", binary values are uppercase hex, BIGINT and DECIMAL
// are strings, BIT is a decimal string and -0 is -0.0.
func TestJSONLRowsEncodeValues(t *testing.T) {
	tab, _ := jsonlTable()
	rows := [][]sqlvalue.Value{jsonlValueRow(), jsonlNullRow(), jsonlEmptyRow()}
	parts := dataParts(NewJSONL(datafile.Options{}), "d", tab, rows)
	if len(parts) != 1 {
		t.Fatalf("got %d files, want 1", len(parts))
	}
	var out bytes.Buffer
	if err := parts[0](&out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	want := `{"id":1,"u":"18446744073709551615","d":"12345678901234567890.1234567890","b":"DEADBEEF","f":-0.0,"s":"a\"b\\c\n\t\u0001日本","dt":"2024-01-02 03:04:05.000000","bits":"5","y":2024}` + "\n" +
		`{"id":2,"u":"0","d":"0.00","b":null,"f":null,"s":null,"dt":null,"bits":null,"y":null}` + "\n" +
		`{"id":3,"u":"0","d":"0.00","b":"","f":1.5,"s":"","dt":null,"bits":null,"y":null}` + "\n"
	if got != want {
		t.Errorf("rows = %q\nwant %q", got, want)
	}
	for i, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Errorf("line %d is not a JSON object: %v", i+1, err)
		}
	}
	// The keys stay in column order.
	if strings.Index(got, `"id"`) > strings.Index(got, `"u"`) || strings.Index(got, `"s"`) > strings.Index(got, `"dt"`) {
		t.Errorf("columns are not in column order: %q", got)
	}
}

// A value that is not valid UTF-8 stops the run with an error that names the
// table and the column and never shows the value.
func TestJSONLInvalidUTF8ValueFails(t *testing.T) {
	tab, _ := jsonlTable()
	bad := jsonlValueRow()
	bad[5] = sqlvalue.NewValue("VARCHAR", []byte{'o', 'k', 0xff, 0xfe}, false)
	parts := dataParts(NewJSONL(datafile.Options{}), "d", tab, [][]sqlvalue.Value{bad})
	err := parts[0](&bytes.Buffer{})
	if err == nil {
		t.Fatal("an invalid UTF-8 value was accepted")
	}
	for _, want := range []string{`table "d.t"`, `column "s"`, "not valid UTF-8"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	for _, value := range []string{"\xff", "ok"} {
		if strings.Contains(err.Error(), value) {
			t.Errorf("error shows the value: %q", err)
		}
	}
}

// A value whose character set has no character for its bytes, or whose original
// bytes the server could not return, stops the run instead of writing the
// replacement character the server made of it.
func TestJSONLValueWithOriginalBytesFails(t *testing.T) {
	tab, _ := jsonlTable()
	for name, v := range map[string]sqlvalue.Value{
		"original":      sqlvalue.NewValueWithOriginal("VARCHAR", []byte("?"), "cp932", []byte{0x85, 0x40}),
		"lost original": sqlvalue.NewValueWithLostOriginal("VARCHAR", []byte("?"), "cp932"),
	} {
		row := jsonlValueRow()
		row[5] = v
		parts := dataParts(NewJSONL(datafile.Options{}), "d", tab, [][]sqlvalue.Value{row})
		err := parts[0](&bytes.Buffer{})
		if err == nil {
			t.Errorf("%s: a value with bytes of its character set was accepted", name)
			continue
		}
		if !strings.Contains(err.Error(), "cp932") || !strings.Contains(err.Error(), `table "d.t"`) || !strings.Contains(err.Error(), `column "s"`) {
			t.Errorf("%s: error = %q, want the table, column and character set", name, err)
		}
		if strings.Contains(err.Error(), "?") {
			t.Errorf("%s: error shows the value: %q", name, err)
		}
	}
}

// A numeric value that is not a JSON number is an error, not broken JSON.
func TestJSONLNonNumberValueFails(t *testing.T) {
	tab, _ := jsonlTable()
	row := jsonlValueRow()
	row[0] = sqlvalue.NewValue("INT", []byte("12x"), false)
	parts := dataParts(NewJSONL(datafile.Options{}), "d", tab, [][]sqlvalue.Value{row})
	err := parts[0](&bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), `column "id"`) || !strings.Contains(err.Error(), "JSON number") {
		t.Fatalf("err = %v, want a JSON number error for the column", err)
	}
	if strings.Contains(err.Error(), "12x") {
		t.Errorf("error shows the value: %q", err)
	}
}

// A ZEROFILL column and YEAR 0 print with leading zeros at the server; a JSON
// number must not carry them.
func TestJSONLZeroPaddedNumbers(t *testing.T) {
	def := source.TableDef{Columns: []source.ColumnDef{
		{Name: "zf", Type: "int(8) unsigned zerofill", DataType: "int"},
		{Name: "y", Type: "year", DataType: "year"},
	}}
	tab := source.TableInfo{Name: "t", Columns: []sqlvalue.Column{
		{Name: "zf", TypeName: "UNSIGNED INT"}, {Name: "y", TypeName: "YEAR"}}, Def: &def}
	row := []sqlvalue.Value{
		sqlvalue.NewValue("UNSIGNED INT", []byte("00000005"), false),
		sqlvalue.NewValue("YEAR", []byte("0000"), false),
	}
	parts := dataParts(NewJSONL(datafile.Options{}), "d", tab, [][]sqlvalue.Value{row})
	if len(parts) != 1 {
		t.Fatalf("got %d files, want 1", len(parts))
	}
	var out bytes.Buffer
	if err := parts[0](&out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "{\"zf\":5,\"y\":0}\n"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestCanonicalNumber(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"0000", "0", true},
		{"00000005", "5", true},
		{"-0005", "-5", true},
		{"0001.50", "1.50", true},
		{"0001e3", "1e3", true},
		{"12x", "", false},
		{"0001.", "", false},
		{"abc", "", false},
		{"", "", false},
	} {
		got, ok := canonicalNumber([]byte(c.in))
		if string(got) != c.want || ok != c.ok {
			t.Errorf("canonicalNumber(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// A table without rows still gets one empty data file.
func TestJSONLEmptyTableOneFile(t *testing.T) {
	tab, _ := jsonlTable()
	parts := dataParts(NewJSONL(datafile.Options{}), "d", tab, nil)
	if len(parts) != 1 {
		t.Fatalf("got %d files for an empty table, want 1", len(parts))
	}
	var out bytes.Buffer
	if err := parts[0](&out); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("empty table wrote %q", out.String())
	}
}

// --rows-per-file cuts a JSON Lines table at the same rows and gives every part
// the same rows as the SQL output: the same key hash over the row text.
func TestJSONLRowsPerFileSplitsLikeSQL(t *testing.T) {
	// A simpler two-column table, so the SQL part can be counted row by row.
	tab := source.TableInfo{Name: "t", Columns: []sqlvalue.Column{
		{Name: "id", TypeName: "INT"}, {Name: "s", TypeName: "VARCHAR"}}, OrderBy: []string{"id"}}
	def := source.TableDef{Columns: []source.ColumnDef{
		{Name: "id", Type: "int", DataType: "int"}, {Name: "s", Type: "varchar(15)", DataType: "varchar"}}}
	tab.Def = &def
	var rows [][]sqlvalue.Value
	for i := range 200 {
		rows = append(rows, []sqlvalue.Value{
			sqlvalue.NewValue("INT", []byte(strconvItoa(i)), false),
			sqlvalue.NewValue("VARCHAR", []byte("row"+strconvItoa(i)), false),
		})
	}
	opt := datafile.Options{RowsPerFile: 13, RowsPerInsert: 1000, MaxInsertBytes: 1048576}
	jsonlParts := dataParts(NewJSONL(opt), "d", tab, rows)
	sqlParts := dataParts(NewMySQL(opt), "d", tab, rows)
	if len(jsonlParts) < 2 || len(jsonlParts) != len(sqlParts) {
		t.Fatalf("jsonl split into %d files, SQL into %d; want the same (more than one)", len(jsonlParts), len(sqlParts))
	}
	for i := range jsonlParts {
		var jb, sb bytes.Buffer
		if err := jsonlParts[i](&jb); err != nil {
			t.Fatal(err)
		}
		if err := sqlParts[i](&sb); err != nil {
			t.Fatal(err)
		}
		jsonlRows := strings.Count(jb.String(), "\n")
		sqlRows := 0
		for line := range strings.SplitSeq(sb.String(), "\n") {
			if strings.HasPrefix(line, "(") {
				sqlRows++
			}
		}
		if jsonlRows != sqlRows {
			t.Errorf("part %d: JSON Lines has %d rows, SQL has %d", i+1, jsonlRows, sqlRows)
		}
	}
	// Changing a non-key column does not move a boundary.
	changed := make([][]sqlvalue.Value, len(rows))
	for i, r := range rows {
		changed[i] = []sqlvalue.Value{r[0], sqlvalue.NewValue("VARCHAR", []byte("other"+strconvItoa(i)), false)}
	}
	changedParts := dataParts(NewJSONL(opt), "d", tab, changed)
	if len(changedParts) != len(jsonlParts) {
		t.Fatalf("changing a non-key column changed the number of files: %d -> %d", len(jsonlParts), len(changedParts))
	}
	for i, p := range changedParts {
		var b bytes.Buffer
		if err := p(&b); err != nil {
			t.Fatal(err)
		}
		var jb bytes.Buffer
		if err := jsonlParts[i](&jb); err != nil {
			t.Fatal(err)
		}
		if strings.Count(b.String(), "\n") != strings.Count(jb.String(), "\n") {
			t.Errorf("part %d changed its rows when a non-key column changed", i+1)
		}
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// Generated columns are left out with a warning, as in the other writers, and
// views are not output with a warning.
func TestJSONLWarnsGeneratedColumnsAndViews(t *testing.T) {
	tab, def := jsonlTable()
	def.Columns = append(def.Columns, source.ColumnDef{Name: "g", Type: "int", DataType: "int", Generated: true})
	sc := Schema{DB: "d", Tables: []source.TableInfo{tab}, Defs: map[string]source.TableDef{"t": def},
		Views: []schemafile.View{{Name: "v"}}}
	var got []Warning
	sc.Warn = func(w Warning) { got = append(got, w) }
	var out bytes.Buffer
	if err := NewJSONL(datafile.Options{}).WriteSchema(&out, sc); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Tables []struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, c := range doc.Tables[0].Columns {
		if c.Name == "g" {
			t.Error("generated column g is in schema.json")
		}
	}
	var msgs []string
	for _, w := range got {
		msgs = append(msgs, w.Message)
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"generated column `g` is not output", "view `v` is not output"} {
		if !strings.Contains(all, want) {
			t.Errorf("warnings %q do not contain %q", all, want)
		}
	}
}

// With a mark, schema.json has a "masked" object with the rules hash and salt
// fingerprint of the SQL marker line (B-299); data files have no marker, and
// clearing the mark gives the plain schema back.
func TestJSONLMaskedSchemaAndNoDataMarker(t *testing.T) {
	tab, def := jsonlTable()
	sc := Schema{DB: "d", Tables: []source.TableInfo{tab}, Defs: map[string]source.TableDef{"t": def}}
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  d.t.id:\n    use: keep\n"), mask.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	salt, err := mask.LoadSalt("", func(string) string { return "0123456789abcdef" })
	if err != nil {
		t.Fatal(err)
	}
	mark := mask.Marker(rules, &salt)
	w := NewJSONL(datafile.Options{})
	var plain bytes.Buffer
	if err := w.WriteSchema(&plain, sc); err != nil {
		t.Fatal(err)
	}
	w.SetMarker(mark)
	var marked bytes.Buffer
	if err := w.WriteSchema(&marked, sc); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Masked *struct {
			Rules string `json:"rules"`
			Salt  string `json:"salt"`
		} `json:"masked"`
	}
	if err := json.Unmarshal(marked.Bytes(), &doc); err != nil {
		t.Fatalf("schema.json: %v\n%s", err, marked.Bytes())
	}
	if doc.Masked == nil {
		t.Fatalf("marked schema.json has no masked key:\n%s", marked.Bytes())
	}
	if doc.Masked.Rules != rules.Hash || doc.Masked.Salt != mask.Fingerprint(&salt) {
		t.Errorf("masked = %+v, want rules %q and salt %q", *doc.Masked, rules.Hash, mask.Fingerprint(&salt))
	}
	// The same values as the rules= and salt= of the SQL marker line.
	if want := "rules=" + doc.Masked.Rules + " salt=" + doc.Masked.Salt; !strings.Contains(mark, want) {
		t.Errorf("marker %q does not hold %q", mark, want)
	}
	if strings.Contains(plain.String(), `"masked"`) {
		t.Errorf("unmasked schema.json has a masked key:\n%s", plain.Bytes())
	}
	w.SetMarker("")
	var reset bytes.Buffer
	if err := w.WriteSchema(&reset, sc); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain.Bytes(), reset.Bytes()) {
		t.Error("clearing the mark did not give the plain schema.json back")
	}
	// Data files stay as they are: no marker of any kind in them.
	rows := [][]sqlvalue.Value{jsonlValueRow()}
	plainData := dataParts(NewJSONL(datafile.Options{}), "d", tab, rows)[0]
	markedW := NewJSONL(datafile.Options{})
	markedW.SetMarker(mark)
	markedData := dataParts(markedW, "d", tab, rows)[0]
	var a, b bytes.Buffer
	if err := plainData(&a); err != nil {
		t.Fatal(err)
	}
	if err := markedData(&b); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Errorf("the mark changed a data file:\n got: %q\nwant: %q", b.String(), a.String())
	}
	if strings.Contains(b.String(), "mysqldance: masked") || strings.Contains(b.String(), `"masked"`) {
		t.Errorf("a data file has the mark: %q", b.String())
	}
}

// An unmasked schema.json is byte for byte what it was before the masked key
// was added (B-299): the key is left out and the format version is unchanged.
func TestJSONLUnmaskedSchemaBytes(t *testing.T) {
	def := source.TableDef{Columns: []source.ColumnDef{{Name: "id", Type: "int", DataType: "int"}}}
	tab := source.TableInfo{Name: "t", Columns: []sqlvalue.Column{{Name: "id", TypeName: "INT"}}, Def: &def}
	sc := Schema{DB: "d", Tables: []source.TableInfo{tab}, Defs: map[string]source.TableDef{"t": def}}
	var out bytes.Buffer
	if err := NewJSONL(datafile.Options{}).WriteSchema(&out, sc); err != nil {
		t.Fatal(err)
	}
	want := `{
  "database": "d",
  "format": "mysqldance-jsonl-1",
  "formats": {
    "number": "JSON number (TINYINT, SMALLINT, MEDIUMINT, INT and their UNSIGNED forms, YEAR, FLOAT, DOUBLE, REAL); negative zero is written -0.0",
    "decimal-string": "JSON string of decimal digits (BIGINT, DECIMAL, NUMERIC, BIT); BIGINT and DECIMAL keep every digit, and the width of a BIT column is in its type",
    "hex-string": "JSON string of uppercase hex digits without a prefix (BINARY, VARBINARY, BLOB, GEOMETRY, VECTOR)",
    "string": "JSON string of UTF-8 text (CHAR, VARCHAR, TEXT, ENUM, SET, JSON)",
    "date-time": "JSON string in MySQL's text format, such as 2024-01-02 03:04:05.000000 (DATE, DATETIME, TIMESTAMP, TIME)"
  },
  "null": "JSON null; an empty string is \"\"",
  "text": "text is UTF-8 as it is (non-ASCII is not \\uXXXX-escaped); quotes, backslashes and control characters use JSON escapes",
  "tables": [
    {
      "name": "t",
      "columns": [
        {
          "name": "id",
          "type": "int",
          "nullable": false,
          "charset": "",
          "format": "number"
        }
      ]
    }
  ]
}
`
	if got := out.String(); got != want {
		t.Errorf("unmasked schema.json changed:\n%s\nwant:\n%s", got, want)
	}
}
