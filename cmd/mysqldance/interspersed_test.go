package main

import (
	"errors"
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"
)

// newInterspersedSet is a flag set with a string flag, a bool flag and a repeatable flag.
func newInterspersedSet() (*flag.FlagSet, *string, *bool, *[]string) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o string
	var v bool
	var list []string
	fs.StringVar(&o, "o", "", "")
	fs.BoolVar(&v, "v", false, "")
	fs.Func("x", "", func(s string) error { list = append(list, s); return nil })
	return fs, &o, &v, &list
}

func TestParseInterspersed(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		pos  []string
		o    string
		v    bool
		x    []string
	}{
		{"flags first", []string{"-o", "out", "-v", "a", "b"}, []string{"a", "b"}, "out", true, nil},
		{"flags after", []string{"a", "b", "-o", "out", "-v"}, []string{"a", "b"}, "out", true, nil},
		{"flags between", []string{"a", "-o", "out", "b", "-v"}, []string{"a", "b"}, "out", true, nil},
		{"flags on both sides", []string{"-v", "a", "-o", "out"}, []string{"a"}, "out", true, nil},
		{"equals form after", []string{"a", "--o=out"}, []string{"a"}, "out", false, nil},
		{"no arguments", nil, nil, "", false, nil},
		{"only flags", []string{"-v"}, nil, "", true, nil},
		{"only positionals", []string{"a", "b"}, []string{"a", "b"}, "", false, nil},
		{"a lone dash is positional", []string{"-", "a"}, []string{"-", "a"}, "", false, nil},
		{"a lone dash after a flag", []string{"-v", "-", "-o", "out"}, []string{"-"}, "out", true, nil},
		{"terminator first", []string{"--", "-a", "--b"}, []string{"-a", "--b"}, "", false, nil},
		{"terminator after positional", []string{"a", "-v", "--", "-o", "b"}, []string{"a", "-o", "b"}, "", true, nil},
		{"terminator after flags", []string{"-o", "out", "--", "a"}, []string{"a"}, "out", false, nil},
		{"terminator then nothing", []string{"a", "--"}, []string{"a"}, "", false, nil},
		{"terminator twice", []string{"--", "--", "a"}, []string{"--", "a"}, "", false, nil},
		// "--" as the value of a flag is a value, not the terminator.
		{"terminator-looking value", []string{"-o", "--", "a", "-v"}, []string{"a"}, "--", true, nil},
		{"terminator-looking value after positional", []string{"a", "-o", "--", "b"}, []string{"a", "b"}, "--", false, nil},
		{"terminator-looking value then terminator", []string{"-o", "--", "--", "-v"}, []string{"-v"}, "--", false, nil},
		// A flag made with fs.Func / fs.Var is not a bool, so it takes the next argument, "--" included.
		{"custom flag takes the terminator-looking value", []string{"-x", "--", "a", "-v"}, []string{"a"}, "", true, []string{"--"}},
		{"custom flag before the terminator", []string{"-x", "1", "--", "-db"}, []string{"-db"}, "", false, []string{"1"}},
		// A repeated flag keeps working across the runs: the last value wins, a repeatable one collects.
		{"last value wins", []string{"-o", "a", "p", "-o", "b"}, []string{"p"}, "b", false, nil},
		{"repeatable flag collects", []string{"-x", "1", "p", "-x", "2", "q", "-x", "3"}, []string{"p", "q"}, "", false, []string{"1", "2", "3"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs, o, v, x := newInterspersedSet()
			pos, err := parseInterspersed(fs, tt.args)
			if err != nil {
				t.Fatalf("parseInterspersed(%q): %v", tt.args, err)
			}
			if !reflect.DeepEqual(pos, tt.pos) && (len(pos) != 0 || len(tt.pos) != 0) {
				t.Errorf("positionals = %q, want %q", pos, tt.pos)
			}
			if *o != tt.o || *v != tt.v || !reflect.DeepEqual(*x, tt.x) {
				t.Errorf("o=%q v=%v x=%q, want o=%q v=%v x=%q", *o, *v, *x, tt.o, tt.v, tt.x)
			}
		})
	}
}

func TestParseInterspersedErrors(t *testing.T) {
	for _, args := range [][]string{
		{"a", "--bogus"},     // unknown flag after a positional
		{"a", "-o"},          // a flag with no value, at the end
		{"--bogus", "a"},     // unknown flag first
		{"a", "-v=notabool"}, // bad bool value
	} {
		fs, _, _, _ := newInterspersedSet()
		if _, err := parseInterspersed(fs, args); err == nil {
			t.Errorf("parseInterspersed(%q) = nil error, want one", args)
		}
	}
}

func TestParseInterspersedHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"a", "--help"}, {"a", "-help", "b"}, {"a", "-h"}} {
		fs, _, _, _ := newInterspersedSet()
		_, err := parseInterspersed(fs, args)
		if !errors.Is(err, flag.ErrHelp) {
			t.Errorf("parseInterspersed(%q) = %v, want flag.ErrHelp", args, err)
		}
	}
}

func TestParseInterspersedVisit(t *testing.T) {
	// fs.Visit must see a flag given after a positional, like the option file code uses it.
	fs, _, _, _ := newInterspersedSet()
	if _, err := parseInterspersed(fs, []string{"a", "-o", "out"}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	fs.Visit(func(f *flag.Flag) { seen = append(seen, f.Name) })
	if strings.Join(seen, ",") != "o" {
		t.Errorf("visited %q, want o", seen)
	}
}
