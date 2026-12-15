// Package maskbench measures the cost of the per-cell transformations of data
// masking (B-201). The string transform is the real hash_keep_shape (B-167) and
// the JSON rewrite the real one of a path rule (B-169); the encoding/json round
// trip B-201 first measured is kept as a baseline. It holds only benchmarks: they
// run with `go test -bench`; `task test` compiles them but does not run them.
// They call the product's mask and sqlvalue packages and change nothing in them.
//
//	go test ./internal/maskbench -run '^$' -bench . -benchmem
package maskbench

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

var key = []byte("maskbench-fixed-key-0123456789ab")

// shaper runs the real hash_keep_shape transform (internal/mask). One shaper
// is owned by one goroutine of a benchmark; the transform itself is safe to
// share, as in a dump. mac and sum are for BenchmarkHMACOnly, the floor.
type shaper struct {
	fn  mask.Func
	mac hash.Hash
	sum []byte
}

func newShaper() *shaper {
	tr, ok := mask.DefaultRegistry().Lookup("hash_keep_shape")
	if !ok {
		panic("hash_keep_shape is not registered")
	}
	fn, err := tr.Build(mask.BuildContext{
		Column: mask.Column{Name: "c", TypeName: "VARCHAR", CharacterSet: "utf8mb4"},
		Key:    key,
	})
	if err != nil {
		panic(err)
	}
	return &shaper{fn: fn, mac: hmac.New(sha256.New, key), sum: make([]byte, 0, sha256.Size)}
}

// shape returns the masked value: the same length in bytes and characters, and
// the same class for every character. It returns nil when the transform refuses
// the value (invalid UTF-8).
func (s *shaper) shape(v []byte) []byte {
	out, err := s.fn(mask.Input{Value: sqlvalue.NewValue("VARCHAR", v, false)})
	if err != nil {
		return nil
	}
	return out.Bytes()
}

// cell builds a deterministic cell of about n bytes of the given class.
func cell(class string, n int) []byte {
	var b []byte
	switch class {
	case "ascii":
		const alpha = "abcXYZ0123456789"
		for len(b) < n {
			b = append(b, alpha[len(b)%len(alpha)])
		}
	case "japanese":
		for len(b)+3 <= n {
			b = utf8.AppendRune(b, 0x3042+rune(len(b)/3%80))
		}
	case "emoji":
		for len(b)+4 <= n {
			b = utf8.AppendRune(b, 0x1F600+rune(len(b)/4%80))
		}
	}
	return b
}

var sizes = []int{8, 32, 256}
var classes = []string{"ascii", "japanese", "emoji"}

// BenchmarkHMACOnly is the floor: one HMAC-SHA256 of the cell, no shaping.
func BenchmarkHMACOnly(b *testing.B) {
	for _, n := range sizes {
		b.Run(fmt.Sprintf("ascii/%dB", n), func(b *testing.B) {
			v := cell("ascii", n)
			s := newShaper()
			b.SetBytes(int64(len(v)))
			b.ReportAllocs()
			for b.Loop() {
				s.mac.Reset()
				s.mac.Write(v)
				s.sum = s.mac.Sum(s.sum[:0])
			}
		})
	}
}

// BenchmarkShape is (a): HMAC plus a same-length, same-class output.
func BenchmarkShape(b *testing.B) {
	for _, c := range classes {
		for _, n := range sizes {
			b.Run(fmt.Sprintf("%s/%dB", c, n), func(b *testing.B) {
				v := cell(c, n)
				s := newShaper()
				got := s.shape(v)
				if len(got) != len(v) || bytes.Equal(got, v) {
					b.Fatalf("shape: len %d -> %d, same=%v", len(v), len(got), bytes.Equal(got, v))
				}
				if bad := s.shape([]byte("ab\xffcd")); bad != nil {
					b.Fatalf("invalid UTF-8 must be refused, got %q", bad)
				}
				b.SetBytes(int64(len(v)))
				b.ReportAllocs()
				for b.Loop() {
					s.shape(v)
				}
			})
		}
	}
}

// jsonDoc builds a JSON document of about n bytes with the value to rewrite
// at user.email. Numbers include ones a float64 cannot hold.
func jsonDoc(n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"user":{"email":"taro.yamada@example.com","name":"山田太郎"},"items":[`)
	for i := 0; ; i++ {
		item := fmt.Sprintf(`{"id":%d,"big":12345678901234567890.123456789,"price":%d.50,"note":"item-%d","tags":["a","b"]}`, i, i, i)
		if sb.Len()+len(item)+2 > n {
			break
		}
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(item)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}

var jsonSizes = []struct {
	name string
	n    int
}{{"200B", 200}, {"2KB", 2 << 10}, {"20KB", 20 << 10}}

// parseJSON reads a document, keeping numbers as the text that was read.
func parseJSON(doc []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var root map[string]any
	err := dec.Decode(&root)
	return root, err
}

// rewriteJSONStdlib is the stand-in B-201 first measured, kept as the baseline
// the real rewrite is compared with: parse with encoding/json (numbers kept as
// the text that was read), rewrite user.email and write the document back. It
// changes the bytes it does not rewrite (the order of the keys, the spaces, the
// escapes), which is why the product does not do it.
func rewriteJSONStdlib(s *shaper, doc []byte) ([]byte, error) {
	root, err := parseJSON(doc)
	if err != nil {
		return nil, err
	}
	user, _ := root["user"].(map[string]any)
	if email, ok := user["email"].(string); ok {
		user["email"] = string(s.shape([]byte(email)))
	}
	return json.Marshal(root)
}

// jsonMasker is the real rewrite of a JSON column (B-169): the rule
// "$.user.email: hash_keep_shape" for one column, resolved the way a dump does
// and applied to a row. It is safe for several goroutines, as in a dump.
type jsonMasker struct {
	apply func(row []sqlvalue.Value) error
}

func newJSONMasker() *jsonMasker {
	reg := mask.DefaultRegistry()
	rules, err := mask.Parse([]byte("version: 1\nrules:\n  bench.t.doc:\n    paths:\n      $.user.email:\n        use: hash_keep_shape\n"), reg)
	if err != nil {
		panic(err)
	}
	cat := mask.Catalog{Databases: map[string][]mask.CatalogTable{"bench": {{
		Name:    "t",
		Columns: []mask.CatalogColumn{{Name: "doc", TypeName: "JSON", ColumnType: "json", DataType: "json", Nullable: true}},
	}}}}
	salt, err := mask.LoadSalt("", func(string) string { return string(key) })
	if err != nil {
		panic(err)
	}
	plan, err := rules.Resolve(cat, reg, &salt)
	if err != nil {
		panic(err)
	}
	apply, err := plan.Table("bench", "t", []sqlvalue.Column{{Name: "doc", TypeName: "JSON"}})
	if err != nil {
		panic(err)
	}
	return &jsonMasker{apply: apply}
}

// rewrite masks user.email of the document and keeps every other byte.
func (m *jsonMasker) rewrite(doc []byte) ([]byte, error) {
	row := []sqlvalue.Value{sqlvalue.NewValue("JSON", doc, false)}
	if err := m.apply(row); err != nil {
		return nil, err
	}
	return row[0].Bytes(), nil
}

// BenchmarkJSON is (b): the real rewrite of one path, against the encoding/json
// round trip and a parse alone.
func BenchmarkJSON(b *testing.B) {
	for _, sz := range jsonSizes {
		doc := jsonDoc(sz.n)
		m := newJSONMasker()
		out, err := m.rewrite(doc)
		if err != nil {
			b.Fatal(err)
		}
		// Only the email changes: every other byte, the numbers included, is as read.
		const email = `"taro.yamada@example.com"`
		before, after, _ := bytes.Cut(doc, []byte(email))
		if !json.Valid(out) || !bytes.HasPrefix(out, before) || !bytes.HasSuffix(out, after) || len(out) != len(doc) || bytes.Equal(out, doc) {
			b.Fatal("the rewrite changed more than the email, or nothing")
		}
		s := newShaper()
		if _, err := rewriteJSONStdlib(s, doc); err != nil {
			b.Fatal(err)
		}
		b.Run(sz.name+"/full", func(b *testing.B) {
			b.SetBytes(int64(len(doc)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := m.rewrite(doc); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(sz.name+"/stdlib-roundtrip", func(b *testing.B) {
			b.SetBytes(int64(len(doc)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := rewriteJSONStdlib(s, doc); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(sz.name+"/parse-only", func(b *testing.B) {
			b.SetBytes(int64(len(doc)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := parseJSON(doc); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkParallel is (c): the same work on 1, 2, 4 and 8 goroutines.
// ns/op is wall time per cell, so a perfect scale-out divides it by the count.
func BenchmarkParallel(b *testing.B) {
	doc := jsonDoc(2 << 10)
	jm := newJSONMasker()
	v := cell("ascii", 32)
	cases := []struct {
		name string
		work func(s *shaper) error
	}{
		{"shape-ascii-32B", func(s *shaper) error { s.shape(v); return nil }},
		{"json-2KB", func(*shaper) error { _, err := jm.rewrite(doc); return err }},
		{"json-2KB-stdlib", func(s *shaper) error { _, err := rewriteJSONStdlib(s, doc); return err }},
	}
	for _, c := range cases {
		for _, procs := range []int{1, 2, 4, 8} {
			b.Run(fmt.Sprintf("%s/procs=%d", c.name, procs), func(b *testing.B) {
				if procs > runtime.NumCPU() {
					b.Skipf("needs %d CPUs, have %d", procs, runtime.NumCPU())
				}
				prev := runtime.GOMAXPROCS(procs)
				defer runtime.GOMAXPROCS(prev)
				b.ReportAllocs()
				b.RunParallel(func(pb *testing.PB) {
					s := newShaper()
					for pb.Next() {
						if err := c.work(s); err != nil {
							b.Error(err)
							return
						}
					}
				})
			})
		}
	}
}

// BenchmarkShiftNumber is the real shift_number (B-173) on the numeric types: an
// HMAC plus exact big.Rat arithmetic, so it costs more than the string transform
// of a short value.
func BenchmarkShiftNumber(b *testing.B) {
	tr, ok := mask.DefaultRegistry().Lookup("shift_number")
	if !ok {
		b.Fatal("shift_number is not registered")
	}
	cases := []struct {
		name, typeName, columnType, dataType, value string
	}{
		{"int", "INT", "int", "int", "1234567"},
		{"bigint", "BIGINT", "bigint", "bigint", "9007199254740993"},
		{"decimal-10-2", "DECIMAL", "decimal(10,2)", "decimal", "12345.67"},
		{"decimal-30-10", "DECIMAL", "decimal(30,10)", "decimal", "12345678901234567890.1234567891"},
		{"double", "DOUBLE", "double", "double", "1234.5678"},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			fn, err := tr.Build(mask.BuildContext{
				Args:   map[string]any{"percent": mask.Scalar{Kind: mask.ScalarInt, Text: "10"}},
				Column: mask.Column{Name: "c", TypeName: c.typeName, ColumnType: c.columnType, DataType: c.dataType},
				Key:    key,
			})
			if err != nil {
				b.Fatal(err)
			}
			in := mask.Input{Value: sqlvalue.NewValue(c.typeName, []byte(c.value), false)}
			if out, err := fn(in); err != nil || bytes.Equal(out.Bytes(), []byte(c.value)) {
				b.Fatalf("shift: %q, %v", out.Bytes(), err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := fn(in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkGeneralize is the real generalize_date, bucket and keep_prefix (B-198).
// The first two need no key, so they cost only the parsing of the value.
func BenchmarkGeneralize(b *testing.B) {
	cases := []struct {
		name, use, typeName, columnType, dataType, charset, value string
		args                                                      map[string]any
		withKey                                                   bool
	}{
		{"generalize_date-date", "generalize_date", "DATE", "date", "date", "", "2026-05-17", map[string]any{"unit": "month"}, false},
		{"generalize_date-datetime", "generalize_date", "DATETIME", "datetime(3)", "datetime", "", "2026-05-17 12:34:56.789", map[string]any{"unit": "day"}, false},
		{"bucket-int", "bucket", "INT", "int", "int", "", "1234567", map[string]any{"size": mask.Scalar{Kind: mask.ScalarInt, Text: "10"}}, false},
		{"bucket-decimal-10-2", "bucket", "DECIMAL", "decimal(10,2)", "decimal", "", "12345.67", map[string]any{"size": mask.Scalar{Kind: mask.ScalarFloat, Text: "0.5"}}, false},
		{"keep_prefix-8", "keep_prefix", "VARCHAR", "varchar(20)", "varchar", "utf8mb4", "123-4567", map[string]any{"n": int64(3)}, true},
		{"keep_prefix-32", "keep_prefix", "VARCHAR", "varchar(64)", "varchar", "utf8mb4", "abcdefghijklmnopqrstuvwxyz012345", map[string]any{"n": int64(3)}, true},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			tr, ok := mask.DefaultRegistry().Lookup(c.use)
			if !ok {
				b.Fatalf("%s is not registered", c.use)
			}
			ctx := mask.BuildContext{
				Args:   c.args,
				Column: mask.Column{Name: "c", TypeName: c.typeName, ColumnType: c.columnType, DataType: c.dataType, CharacterSet: c.charset},
			}
			if c.withKey {
				ctx.Key = key
			}
			fn, err := tr.Build(ctx)
			if err != nil {
				b.Fatal(err)
			}
			in := mask.Input{Value: sqlvalue.NewValue(c.typeName, []byte(c.value), false)}
			if out, err := fn(in); err != nil || bytes.Equal(out.Bytes(), []byte(c.value)) {
				b.Fatalf("%s: %q, %v", c.use, out.Bytes(), err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := fn(in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
