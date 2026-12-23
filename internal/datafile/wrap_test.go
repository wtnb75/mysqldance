package datafile

import (
	"strings"
	"testing"
)

func wrappedFiles(t *testing.T, rows [][]string, opt Options) []string {
	t.Helper()
	files := streamFiles(t, rows, []int{0}, false, opt, func(s *Stream) { s.WrapStatements("B;\n", "C;\n") })
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.String()
	}
	return out
}

func TestStreamWrapStatements(t *testing.T) {
	got := wrappedFiles(t, [][]string{{"1", "x"}, {"2", "y"}}, Options{RowsPerInsert: 1})
	want := "H;\nB;\nINSERT INTO `t` VALUES\n(1,x);\nINSERT INTO `t` VALUES\n(2,y);\nC;\nF;\n"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestStreamWrapStatementsNoRows(t *testing.T) {
	got := wrappedFiles(t, nil, Options{RowsPerFile: 3})
	if len(got) != 1 || got[0] != "H;\nF;\n" {
		t.Fatalf("got %q, want the bare header and footer", got)
	}
}

// Every file of a split table is its own transaction, and the wrapping moves
// neither a statement nor a file boundary.
func TestStreamWrapStatementsEveryFile(t *testing.T) {
	rows := makeRows(1000)
	opt := Options{RowsPerFile: 50, RowsPerInsert: 10}
	got := wrappedFiles(t, rows, opt)
	plain := streamFiles(t, rows, []int{0}, false, opt)
	if len(got) < 2 || len(got) != len(plain) {
		t.Fatalf("%d files, plain %d; want several and the same number", len(got), len(plain))
	}
	for i, text := range got {
		if !strings.HasPrefix(text, "H;\nB;\nINSERT INTO `t` VALUES\n") || !strings.HasSuffix(text, ");\nC;\nF;\n") {
			t.Fatalf("file %d is not wrapped:\n%s", i, text)
		}
		if strings.Count(text, "B;\n") != 1 || strings.Count(text, "C;\n") != 1 {
			t.Fatalf("file %d has more than one transaction:\n%s", i, text)
		}
		unwrapped := strings.Replace(strings.Replace(text, "B;\n", "", 1), "C;\n", "", 1)
		if unwrapped != plain[i].String() {
			t.Fatalf("file %d differs beyond the wrapping", i)
		}
	}
}
