package maskbench

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// scanReplacer runs the real scan_replace transform (B-188) with the built-in
// rule sets named. The transform is safe to share between goroutines.
func scanReplacer(b *testing.B, sets ...string) mask.Func {
	b.Helper()
	tr, ok := mask.DefaultRegistry().Lookup("scan_replace")
	if !ok {
		b.Fatal("scan_replace is not registered")
	}
	fn, err := tr.Build(mask.BuildContext{
		Args:     map[string]any{"builtin": sets},
		Column:   mask.Column{Name: "c", TypeName: "TEXT", CharacterSet: "utf8mb4"},
		Database: "d", Table: "t",
		Key: key,
	})
	if err != nil {
		b.Fatal(err)
	}
	return fn
}

// freeText builds a deterministic text of about n bytes of plain words, with
// `hits` e-mail addresses and telephone numbers spread over it.
func freeText(n, hits int) []byte {
	const words = "the customer called about the delivery and asked us to check the order again "
	var sb strings.Builder
	insert := n / (hits + 1)
	next := insert
	for i := 0; sb.Len() < n; i++ {
		if hits > 0 && sb.Len() >= next {
			if i%2 == 0 {
				fmt.Fprintf(&sb, "user%d@example.com ", i)
			} else {
				sb.WriteString("tel 03-1234-5678 ")
			}
			next += insert
			hits--
			continue
		}
		sb.WriteString(words)
	}
	return []byte(sb.String())
}

// BenchmarkScanReplace measures the cell of a free-text column: the regular
// expressions of the rule set run over every cell, whether or not they match.
func BenchmarkScanReplace(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		for _, hits := range []int{0, 1, 5} {
			b.Run(fmt.Sprintf("pii/%dB/hits=%d", n, hits), func(b *testing.B) {
				fn := scanReplacer(b, "pii")
				v := freeText(n, hits)
				in := mask.Input{Value: sqlvalue.NewValue("TEXT", v, false)}
				got, err := fn(in)
				if err != nil {
					b.Fatal(err)
				}
				if changed := !bytes.Equal(got.Bytes(), v); changed != (hits > 0) {
					b.Fatalf("changed = %v with %d hits", changed, hits)
				}
				b.SetBytes(int64(len(v)))
				b.ReportAllocs()
				for b.Loop() {
					if _, err := fn(in); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkScanReplaceParallel is the same work on 1, 2, 4 and 8 cores.
func BenchmarkScanReplaceParallel(b *testing.B) {
	v := freeText(1000, 1)
	for _, procs := range []int{1, 2, 4, 8} {
		b.Run(fmt.Sprintf("pii/1000B/hits=1/procs=%d", procs), func(b *testing.B) {
			if procs > runtime.NumCPU() {
				b.Skipf("needs %d CPUs, have %d", procs, runtime.NumCPU())
			}
			prev := runtime.GOMAXPROCS(procs)
			defer runtime.GOMAXPROCS(prev)
			fn := scanReplacer(b, "pii")
			in := mask.Input{Value: sqlvalue.NewValue("TEXT", v, false)}
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if _, err := fn(in); err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}
