package mask

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"sync"

	"mysqldance/internal/sqlvalue"
)

// bytesTypes are the column types hash_bytes applies to: the binary strings and
// the BLOBs. BIT, JSON, the character strings and the spatial types are not here.
var bytesTypes = []string{"BINARY", "VARBINARY", "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB"}

// hashBytesTransform replaces the bytes of a value with others of the same length,
// chosen by the value and the salt, so that the same value gives the same output
// in every table and column, and the size of the row and the I/O stay as they
// were (B-189). The output is HMAC-SHA256(key, value) as the seed, then the
// blocks HMAC-SHA256(key, seed || counter) joined and cut to the length of the
// value. NULL stays NULL and an empty value stays empty.
//
// BreaksKeys and UniqueChecked as hash_keep_shape: two values can give one output
// (a short value has few of them), so the dump compares the rows of a unique
// index after the transform and stops at a collision. The ordering key is
// refused for a binary column by the check of the sort (checkSortable).
var hashBytesTransform = Transform{
	Name:          "hash_bytes",
	Types:         bytesTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	Build:         buildHashBytes,
}

func buildHashBytes(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "hash_bytes")
	}
	key := c.Key
	// An HMAC state is not safe for two goroutines, and the tables of a dump are
	// read in parallel, so each call takes a state from the pool.
	pool := &sync.Pool{New: func() any { return &bytesState{h: hmac.New(sha256.New, key)} }}
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		raw := in.Value.Bytes()
		if len(raw) == 0 {
			return in.Value, nil
		}
		st := pool.Get().(*bytesState)
		out := st.fill(raw)
		pool.Put(st)
		return sqlvalue.NewValue(in.Value.Type(), out, false), nil
	}, nil
}

// bytesState is an HMAC state and the buffers of one call. Nothing here grows with
// the value: the only allocation per value is the output, so a value of several
// megabytes costs the value and its replacement.
type bytesState struct {
	h    hash.Hash
	seed [sha256.Size]byte
	ctr  [sha256.Size + 4]byte
	blk  [sha256.Size]byte
}

// fill returns len(raw) bytes of the key stream of raw.
func (s *bytesState) fill(raw []byte) []byte {
	s.h.Reset()
	s.h.Write(raw)
	s.h.Sum(s.seed[:0])
	copy(s.ctr[:], s.seed[:])
	out := make([]byte, len(raw))
	for n, c := 0, uint32(0); n < len(out); c++ {
		binary.BigEndian.PutUint32(s.ctr[sha256.Size:], c)
		s.h.Reset()
		s.h.Write(s.ctr[:])
		s.h.Sum(s.blk[:0])
		n += copy(out[n:], s.blk[:])
	}
	return out
}
