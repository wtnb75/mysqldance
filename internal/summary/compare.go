// Package summary compares two streams of lines and counts the lines added and
// removed. It reads from io.Readers only; it touches neither the database nor
// the file system.
//
// The streams are read once, front to back, and walked together. They are in the
// same order (a table's rows are written in a fixed order), so most lines match
// at the same position. When they differ, the next matching line is looked for
// in a bounded window ahead in both streams. Only a hash and a length are kept
// for each line in the window, so the memory used depends on the window and not
// on the size of the input. When no match is found within the largest window,
// the lines up to there are counted as removed and added, and the result says it
// is not exact.
package summary

import (
	"bufio"
	"fmt"
	"io"
)

const (
	// DefaultWindow is the number of lines ahead that is searched first.
	DefaultWindow = 65536
	// DefaultMaxWindow is the largest number of lines ahead that is searched.
	DefaultMaxWindow = 1000000

	// firstRadius is where a search starts. The search grows from here up to the
	// window, so a change next to the current position does not pay for a
	// window-sized lookup. The result does not depend on it.
	firstRadius = 64

	readBufferSize = 64 << 10
)

// Mode selects how a line is read.
type Mode int

const (
	// Rows compares the records of a data file: only lines that start with "("
	// count, and one trailing "," or ";" is ignored, because whether a row ends
	// its INSERT statement depends on the rows around it. A change in a row
	// counts as one removed and one added row.
	Rows Mode = iota
	// Lines compares every line as it is, including the trailing characters.
	Lines
)

// Options controls Compare. The zero value reads rows with the default windows.
type Options struct {
	Mode Mode
	// Window is the number of lines searched ahead first (default DefaultWindow).
	Window int
	// MaxWindow is the largest number of lines searched ahead (default
	// DefaultMaxWindow). The window doubles from Window up to it.
	MaxWindow int
}

// Result is what Compare counts. Added and Removed count lines (rows in Rows
// mode). Exact is false when a difference was wider than the largest window; the
// counts are then an overstatement, never an understatement. Lines are told
// apart by a 64-bit hash and a length, so the counts are exact up to hash
// collisions (design 15.4).
type Result struct {
	Added   int64
	Removed int64
	Exact   bool
}

// Compare compares before with after and counts the lines added and removed.
func Compare(before, after io.Reader, opt Options) (Result, error) {
	res, _, err := compare(before, after, opt)
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

type stats struct {
	peak int // the most entries held at once, in both streams
}

// entry stands for one line: an FNV-1a hash of its bytes and their number.
type entry struct {
	h uint64
	n int
}

func compare(before, after io.Reader, opt Options) (Result, stats, error) {
	if opt.Window <= 0 {
		opt.Window = DefaultWindow
	}
	if opt.MaxWindow <= 0 {
		opt.MaxWindow = DefaultMaxWindow
	}
	if opt.MaxWindow < opt.Window {
		opt.MaxWindow = opt.Window
	}
	s := &state{
		a:   newQueue(before, opt.Mode),
		b:   newQueue(after, opt.Mode),
		opt: opt,
		idx: map[entry]int{},
	}
	res, err := s.run()
	return res, stats{peak: s.peak}, err
}

type state struct {
	a, b *queue // before, after
	opt  Options
	idx  map[entry]int // first position in a of each entry in the search square
	res  Result
	peak int
}

type found int

const (
	foundMatch found = iota
	// foundNone: both streams ended inside the window and nothing matches.
	foundNone
	// foundLimit: a stream goes on past the window and nothing matched in it.
	// The result is then not exact even if the other stream has ended: matches
	// beyond the window were not looked at (design 15.4; ledger R-275).
	foundLimit
)

func (s *state) run() (Result, error) {
	s.res.Exact = true
	for {
		ea, oka, err := s.a.peek()
		if err != nil {
			return s.res, err
		}
		eb, okb, err := s.b.peek()
		if err != nil {
			return s.res, err
		}
		switch {
		case !oka || !okb:
			// One side is used up: the rest of the other is all removed or added.
			return s.drainBoth()
		case ea == eb:
			s.a.pop(1)
			s.b.pop(1)
			continue
		}
		i, j, how, err := s.search()
		if err != nil {
			return s.res, err
		}
		switch how {
		case foundMatch:
			s.res.Removed += int64(i)
			s.res.Added += int64(j)
			s.a.pop(i)
			s.b.pop(j)
		case foundNone:
			return s.drainBoth()
		case foundLimit:
			// Give up on the window: everything in it is a change.
			s.res.Exact = false
			na, nb := s.a.len(), s.b.len()
			s.res.Removed += int64(na)
			s.res.Added += int64(nb)
			s.a.pop(na)
			s.b.pop(nb)
		}
	}
}

// drainBoth counts the rest of before as removed and the rest of after as added.
func (s *state) drainBoth() (Result, error) {
	na, err := s.a.drain()
	if err != nil {
		return s.res, err
	}
	nb, err := s.b.drain()
	s.res.Removed += na
	s.res.Added += nb
	return s.res, err
}

// search looks for the nearest pair (i, j) with a[i] == b[j], the one with the
// smallest i+j, starting from windows of opt.Window lines and doubling them up
// to opt.MaxWindow while nothing is found.
func (s *state) search() (i, j int, how found, err error) {
	// Clearing a map costs time in proportion to its size, even when it is
	// empty, so a map grown by a wide search must not serve the next small one.
	defer func() {
		if len(s.idx) > 4*firstRadius {
			s.idx = make(map[entry]int, firstRadius)
		}
	}()
	// A search that ends at foundLimit has covered the square of side limit, so
	// the next one starts from there.
	for limit, from := s.opt.Window, firstRadius; ; from, limit = limit, min(limit*2, s.opt.MaxWindow) {
		i, j, how, err = s.searchWithin(from, limit)
		if err != nil || how != foundLimit || limit >= s.opt.MaxWindow {
			return i, j, how, err
		}
	}
}

// searchWithin searches the first limit lines of each stream. It grows a square
// from the side from. A match of cost c lies in a square of side c, so once the
// best cost found is no more than the side searched, nothing nearer exists.
func (s *state) searchWithin(from, limit int) (bi, bj int, how found, err error) {
	for r := min(from, limit); ; {
		if err = s.a.fill(r); err != nil {
			return
		}
		if err = s.b.fill(r); err != nil {
			return
		}
		s.notePeak()
		a, b := s.a.view(r), s.b.view(r)
		clear(s.idx)
		for i, e := range a {
			if _, dup := s.idx[e]; !dup {
				s.idx[e] = i
			}
		}
		best := -1
		for j, e := range b {
			if best >= 0 && j >= best {
				break
			}
			if i, ok := s.idx[e]; ok && (best < 0 || i+j < best) {
				best, bi, bj = i+j, i, j
			}
		}
		switch {
		case best >= 0 && (best < r || r >= limit):
			return bi, bj, foundMatch, nil
		case best >= 0:
			r = min(best+1, limit)
		case len(a) < r && len(b) < r:
			return 0, 0, foundNone, nil
		case r >= limit:
			// A stream with exactly r lines may have ended without the reader
			// knowing yet; look one line further before calling it a limit.
			if err = s.a.fill(r + 1); err != nil {
				return
			}
			if err = s.b.fill(r + 1); err != nil {
				return
			}
			if s.a.len() <= r && s.b.len() <= r {
				return 0, 0, foundNone, nil
			}
			return 0, 0, foundLimit, nil
		default:
			r = min(r*2, limit)
		}
	}
}

func (s *state) notePeak() {
	if n := s.a.len() + s.b.len(); n > s.peak {
		s.peak = n
	}
}

// queue is a stream of entries with a lookahead buffer in front.
type queue struct {
	lr   *lineReader
	buf  []entry
	head int
	eof  bool
}

func newQueue(r io.Reader, mode Mode) *queue {
	return &queue{lr: &lineReader{br: bufio.NewReaderSize(r, readBufferSize), mode: mode}}
}

func (q *queue) len() int { return len(q.buf) - q.head }

// fill reads until n entries are buffered or the stream ends.
func (q *queue) fill(n int) error {
	for q.len() < n && !q.eof {
		e, ok, err := q.lr.next()
		if err != nil {
			return err
		}
		if !ok {
			q.eof = true
			break
		}
		q.buf = append(q.buf, e)
	}
	return nil
}

// view returns up to n buffered entries; call fill first.
func (q *queue) view(n int) []entry {
	return q.buf[q.head:min(q.head+n, len(q.buf))]
}

func (q *queue) peek() (entry, bool, error) {
	if err := q.fill(1); err != nil {
		return entry{}, false, err
	}
	if q.len() == 0 {
		return entry{}, false, nil
	}
	return q.buf[q.head], true, nil
}

// pop drops n buffered entries.
func (q *queue) pop(n int) {
	q.head += n
	if q.head == len(q.buf) {
		q.buf, q.head = q.buf[:0], 0
	} else if q.head > 4096 && q.head*2 > len(q.buf) {
		m := copy(q.buf, q.buf[q.head:])
		q.buf, q.head = q.buf[:m], 0
	}
}

// drain counts and drops the rest of the stream.
func (q *queue) drain() (int64, error) {
	n := int64(q.len())
	q.pop(q.len())
	for !q.eof {
		_, ok, err := q.lr.next()
		if err != nil {
			return n, err
		}
		if !ok {
			q.eof = true
			break
		}
		n++
	}
	return n, nil
}

const (
	fnvOffset64 = 14695981039346656037
	fnvPrime64  = 1099511628211
)

// add feeds bytes to the hash of the line.
func (e *entry) add(p []byte) {
	for _, c := range p {
		e.h = (e.h ^ uint64(c)) * fnvPrime64
	}
	e.n += len(p)
}

// lineReader reads lines of any length. It never holds a whole line: bytes go
// into the hash as they are read.
type lineReader struct {
	br   *bufio.Reader
	mode Mode
}

// next returns the next entry. ok is false at the end of the stream.
func (r *lineReader) next() (e entry, ok bool, err error) {
	for {
		e = entry{h: fnvOffset64}
		// The last byte read so far is held back, because in Rows mode it is
		// left out of the hash when it is the "," or ";" that ends the row.
		var held [1]byte
		hasHeld, isRow, started := false, r.mode == Lines, false
		for final := false; !final; {
			chunk, rerr := r.br.ReadSlice('\n')
			switch rerr {
			case nil:
				final = true
				chunk = chunk[:len(chunk)-1]
			case bufio.ErrBufferFull:
			case io.EOF:
				if len(chunk) == 0 && !started {
					return entry{}, false, nil
				}
				final = true
			default:
				return entry{}, false, fmt.Errorf("read: %w", rerr)
			}
			if !started {
				started = true
				if r.mode == Rows {
					isRow = len(chunk) > 0 && chunk[0] == '('
				}
			}
			if !isRow || len(chunk) == 0 {
				continue
			}
			if hasHeld {
				e.add(held[:])
			}
			last := len(chunk) - 1
			e.add(chunk[:last])
			held[0], hasHeld = chunk[last], true
		}
		if !isRow {
			continue
		}
		if hasHeld && (r.mode == Lines || (held[0] != ',' && held[0] != ';')) {
			e.add(held[:])
		}
		return e, true, nil
	}
}
