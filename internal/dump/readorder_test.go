package dump

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"mysqldance/internal/source"
)

func TestReadOrderLargestFirstTiesByName(t *testing.T) {
	tables := []source.TableInfo{
		{Name: "a", ApproxRows: 10},
		{Name: "b", ApproxRows: 1000},
		{Name: "c", ApproxRows: 10},
		{Name: "d", ApproxRows: 0},
		{Name: "e", ApproxRows: 1000},
	}
	got := readOrder(tables, 2)
	want := []int{1, 4, 0, 2, 3}
	if !slices.Equal(got, want) {
		t.Fatalf("readOrder = %v, want %v", got, want)
	}
}

func TestReadOrderTablesWithoutDataGoLast(t *testing.T) {
	// A table whose rows are not dumped costs no read time, whatever its estimate.
	tables := []source.TableInfo{
		{Name: "a", ApproxRows: 5},
		{Name: "b", ApproxRows: 1000000, NoData: true},
		{Name: "c", ApproxRows: 50},
	}
	got := readOrder(tables, 2)
	want := []int{2, 0, 1}
	if !slices.Equal(got, want) {
		t.Fatalf("readOrder = %v, want %v", got, want)
	}
}

func TestEachTableErrorsAreIndexedByTable(t *testing.T) {
	readers := []*source.Snapshot{{}, {}, {}}
	boom := errors.New("boom")
	errs := eachTable(context.Background(), readers, []int{2, 0, 1}, func(_ context.Context, _ *source.Snapshot, i int) error {
		if i == 1 {
			return boom
		}
		return nil
	})
	if len(errs) != 3 || errs[0] != nil || errs[2] != nil || !errors.Is(errs[1], boom) {
		t.Fatalf("errs = %v, want only errs[1] = boom", errs)
	}
}

func TestEachTableRejectsOrderThatIsNotAPermutation(t *testing.T) {
	// A repeated or out-of-range index would dump one table twice and skip
	// another without an error, so it is refused before anything runs.
	for _, order := range [][]int{{0, 0, 2}, {0, 1, 3}, {-1, 0, 1}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("order %v: eachTable did not panic", order)
				}
			}()
			eachTable(context.Background(), []*source.Snapshot{{}}, order, func(context.Context, *source.Snapshot, int) error {
				t.Errorf("order %v: fn was called", order)
				return nil
			})
		}()
	}
}

func TestReadOrderSingleReaderKeepsTableOrder(t *testing.T) {
	tables := []source.TableInfo{
		{Name: "a", ApproxRows: 1},
		{Name: "b", ApproxRows: 100},
		{Name: "c", ApproxRows: 10},
	}
	got := readOrder(tables, 1)
	want := []int{0, 1, 2}
	if !slices.Equal(got, want) {
		t.Fatalf("readOrder = %v, want %v", got, want)
	}
}

func TestEachTableStartsInGivenOrder(t *testing.T) {
	// A single reader makes the start order observable.
	readers := []*source.Snapshot{{}}
	var mu sync.Mutex
	var started []int
	order := []int{2, 0, 1}
	errs := eachTable(context.Background(), readers, order, func(_ context.Context, _ *source.Snapshot, i int) error {
		mu.Lock()
		started = append(started, i)
		mu.Unlock()
		return nil
	})
	if len(errs) != 3 {
		t.Fatalf("len(errs) = %d, want 3", len(errs))
	}
	if !slices.Equal(started, order) {
		t.Fatalf("started = %v, want %v", started, order)
	}
}
