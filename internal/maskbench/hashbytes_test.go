package maskbench

import (
	"bytes"
	"fmt"
	"testing"

	"mysqldance/internal/mask"
	"mysqldance/internal/sqlvalue"
)

// BenchmarkHashBytes is the real hash_bytes (B-189) on BLOB values of growing
// size. The cost is one HMAC over the value plus one HMAC of 36 bytes for each 32
// bytes of output, so it grows linearly with the size; B/op shows the memory per
// value (the output only).
func BenchmarkHashBytes(b *testing.B) {
	tr, ok := mask.DefaultRegistry().Lookup("hash_bytes")
	if !ok {
		b.Fatal("hash_bytes is not registered")
	}
	fn, err := tr.Build(mask.BuildContext{
		Column: mask.Column{Name: "c", TypeName: "BLOB"},
		Key:    key,
	})
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{16, 256, 4 << 10, 64 << 10, 1 << 20, 8 << 20} {
		b.Run(fmt.Sprintf("%dB", n), func(b *testing.B) {
			raw := bytes.Repeat([]byte{0x00, 0xff, 0x10, 0x7f}, n/4)
			in := mask.Input{Value: sqlvalue.NewValue("BLOB", raw, false)}
			if out, err := fn(in); err != nil || len(out.Bytes()) != n || bytes.Equal(out.Bytes(), raw) {
				b.Fatalf("hash_bytes: len %d, %v", len(out.Bytes()), err)
			}
			b.SetBytes(int64(n))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := fn(in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
