package dump

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"mysqldance/internal/datafile"
	"mysqldance/internal/naming"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// warnWriter is the MySQL writer whose row writers report one warning per table
// ("warn <table>"), and tell warned (when it is not nil) once they were asked.
type warnWriter struct {
	writer.Writer
	warned func(table string)
}

func (w warnWriter) NewRowWriter(db string, t source.TableInfo, open writer.OpenFile) (writer.RowWriter, error) {
	rw, err := w.Writer.NewRowWriter(db, t, open)
	if err != nil {
		return nil, err
	}
	return warnRowWriter{RowWriter: rw, table: t.Name, warned: w.warned}, nil
}

type warnRowWriter struct {
	writer.RowWriter
	table  string
	warned func(table string)
}

func (w warnRowWriter) Warnings() []writer.Warning {
	if w.warned != nil {
		w.warned(w.table)
	}
	return []writer.Warning{{Table: w.table, Message: "warn " + w.table}}
}

// gatedRows reads no rows. The read of a table waits for its gate (when it has
// one) and then runs its hook, so a test decides which table finishes first or
// fails.
type gatedRows struct {
	wait map[string]<-chan struct{}
	// logWait holds a table back until the log has this text (set by
	// runWarnTables, which owns the log).
	logWait map[string]string
	log     *syncBuf
	done    func(table string) error
}

// syncBuf is a log buffer that the tables can write to and the test can read
// at the same time.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (g gatedRows) EachRow(ctx context.Context, t source.TableInfo, _ func([]sqlvalue.Value) error) error {
	if ch := g.wait[t.Name]; ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if want := g.logWait[t.Name]; want != "" {
		deadline := time.Now().Add(10 * time.Second)
		for !strings.Contains(g.log.String(), want) {
			if ctx.Err() != nil || time.Now().After(deadline) {
				return errors.New("timed out waiting for " + want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if g.done != nil {
		return g.done(t.Name)
	}
	return nil
}

func warnTables() []source.TableInfo {
	var tables []source.TableInfo
	for _, name := range []string{"a", "b"} {
		tables = append(tables, source.TableInfo{Name: name, Columns: streamTable.Columns, OrderBy: streamTable.OrderBy, OrderByTypes: streamTable.OrderByTypes})
	}
	return tables
}

// runWarnTables runs writeTables over tables a and b with two readers and
// returns the log and the error.
func runWarnTables(t *testing.T, w writer.Writer, rows gatedRows) (string, error) {
	t.Helper()
	dir := t.TempDir()
	log := &syncBuf{}
	rows.log = log
	opt := Options{OutDir: dir, Log: testLogger(log), Writer: w}
	st := &stage{dir: dir}
	tables := warnTables()
	var tot dbTotals
	_, err := writeTables(context.Background(), opt, []rowSource{rows, rows}, "d", tables, naming.NewPlan("d", []string{"a", "b"}), map[string]string{}, st, &tot)
	return log.String(), err
}

// The write warnings come in table order, however the tables finish. Table a
// waits until the record of b ("table dumped") is in the log, so b finishes
// first; the progress records stay in the order the tables finish.
func TestWriteTablesWarningsInTableOrder(t *testing.T) {
	w := warnWriter{Writer: writer.NewMySQL(datafile.Options{})}
	rows := gatedRows{logWait: map[string]string{"a": "table=b rows"}}
	log, err := runWarnTables(t, w, rows)
	if err != nil {
		t.Fatal(err)
	}
	wa, wb := strings.Index(log, `msg="warn a"`), strings.Index(log, `msg="warn b"`)
	if wa < 0 || wb < 0 || wa > wb {
		t.Errorf("warnings are not in table order (a at %d, b at %d):\n%s", wa, wb, log)
	}
	da, db := strings.Index(log, "table=a rows"), strings.Index(log, "table=b rows")
	if da < 0 || db < 0 || db > da {
		t.Errorf("table dumped records are not in the order the tables finish (b first):\n%s", log)
	}
}

// routedRows reads two rows for table b and none for the others.
type routedRows struct{}

func (routedRows) EachRow(ctx context.Context, t source.TableInfo, fn func([]sqlvalue.Value) error) error {
	if t.Name != "b" {
		return nil
	}
	return fakeRows{n: 2}.EachRow(ctx, t, fn)
}

// A data file name that is taken fails the run after the tables are written;
// the warnings of the tables before it are not logged either.
func TestWriteTablesNameClashLogsNoWriteWarnings(t *testing.T) {
	dir := t.TempDir()
	var log bytes.Buffer
	opt := Options{OutDir: dir, Log: testLogger(&log), Writer: warnWriter{Writer: writer.NewMySQL(datafile.Options{RowsPerFile: 1})}}
	plan := naming.NewPlan("d", []string{"a", "b"})
	// Table b is split into two files; the name of the first one is taken.
	seen := map[string]string{plan.DataFileParts("b", 2)[0]: "something else"}
	var tot dbTotals
	_, err := writeTables(context.Background(), opt, []rowSource{routedRows{}}, "d", warnTables(), plan, seen, &stage{dir: dir}, &tot)
	if err == nil {
		t.Fatal("want an error for the name that is taken")
	}
	if strings.Contains(log.String(), "warn ") {
		t.Errorf("a failed run logged a write warning:\n%s", log.String())
	}
}

// A run that fails reports its error alone: the write warnings of the tables
// that were written are not logged.
func TestWriteTablesFailureLogsNoWriteWarnings(t *testing.T) {
	aWarned := make(chan struct{})
	var once sync.Once
	boom := errors.New("connection lost")
	w := warnWriter{Writer: writer.NewMySQL(datafile.Options{}), warned: func(table string) {
		if table == "a" {
			once.Do(func() { close(aWarned) })
		}
	}}
	rows := gatedRows{
		wait: map[string]<-chan struct{}{"b": aWarned},
		done: func(table string) error {
			if table == "b" {
				return boom
			}
			return nil
		},
	}
	log, err := runWarnTables(t, w, rows)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	// Table a was written before b failed, so its warning existed to be logged.
	if !strings.Contains(log, "table=a rows") {
		t.Fatalf("table a was not written before b failed:\n%s", log)
	}
	if strings.Contains(log, "warn a") {
		t.Errorf("a failed run logged a write warning:\n%s", log)
	}
}
