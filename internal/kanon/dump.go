package kanon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"mysqldance/internal/dumpread"
	"mysqldance/internal/mask"
	"mysqldance/internal/source"
)

// DumpOptions is what RunDump needs (B-197).
type DumpOptions struct {
	// Dir is a directory of the files that mysqldance wrote with --target mysql.
	Dir string
	// Rules holds the columns marked quasi. Only the marks are read: a transform
	// is never run, because the rules need not be the ones that made the dump.
	Rules *mask.Rules
	// K is the threshold; 0 reports only.
	K   int64
	Log *slog.Logger
}

// RunDump measures every table of the dump that has a column marked quasi, from
// the values written in the files.
func RunDump(ctx context.Context, opt DumpOptions) ([]TableReport, error) {
	if opt.Rules == nil {
		return nil, errors.New("no rules")
	}
	dr, err := dumpread.Open(opt.Dir, opt.Log)
	if err != nil {
		return nil, err
	}
	cat, err := dr.Catalog(dr.Databases())
	if err != nil {
		return nil, err
	}
	tables, err := opt.Rules.QuasiTables(cat, mask.DefaultRegistry())
	if err != nil {
		return nil, fmt.Errorf("mask rules: %w", err)
	}
	return Measure(ctx, dumpCounter{dr: dr}, tables, opt.K)
}

// dumpCounter counts the groups of a table by reading its rows from the files.
type dumpCounter struct{ dr *dumpread.Reader }

func (c dumpCounter) Use(ctx context.Context, db string) error { return c.dr.Use(ctx, db) }

// GroupSizes counts the rows of each combination of values of the columns. The
// memory it uses is that of one 128 bit hash and one count per distinct
// combination. Two combinations with the same hash are counted as one; with 128
// bits that is not expected to happen.
func (c dumpCounter) GroupSizes(ctx context.Context, table string, cols []mask.QuasiColumn) ([]SizeCount, error) {
	names := make([]string, len(cols))
	for i, col := range cols {
		names[i] = col.Name
	}
	counts := map[[16]byte]int64{}
	h := sha256.New()
	var sum [sha256.Size]byte
	var lenBuf [8]byte
	err := c.dr.EachCells(ctx, table, names, source.Sample{}, func(cells []sql.RawBytes) error {
		h.Reset()
		for _, cell := range cells {
			// A NULL is its own mark and a value has its length in front, so that
			// neither a NULL nor the place where one column ends can be mistaken
			// for a value.
			if cell == nil {
				_, _ = h.Write([]byte{0})
				continue
			}
			_, _ = h.Write([]byte{1})
			binary.BigEndian.PutUint64(lenBuf[:], uint64(len(cell)))
			_, _ = h.Write(lenBuf[:])
			_, _ = h.Write(cell)
		}
		h.Sum(sum[:0])
		counts[[16]byte(sum[:16])]++
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sizesOf(counts), nil
}

// sizesOf turns the count of each group into the number of groups of each size,
// in the order of the size.
func sizesOf(counts map[[16]byte]int64) []SizeCount {
	bySize := map[int64]int64{}
	for _, n := range counts {
		bySize[n]++
	}
	out := make([]SizeCount, 0, len(bySize))
	for size, groups := range bySize {
		out = append(out, SizeCount{Size: size, Groups: groups})
	}
	slices.SortFunc(out, func(a, b SizeCount) int { return cmp.Compare(a.Size, b.Size) })
	return out
}
