package main

import (
	"flag"
	"strings"
)

// parseInterspersed parses args into fs and returns the positional arguments,
// letting flags and positional arguments be mixed: Go's flag.FlagSet.Parse stops
// at the first positional argument, so it is called again on what follows each
// one. A "--" ends the flags, and everything after it is positional even if it
// starts with "-". A lone "-" is positional. The flags set, a repeated flag and
// -h / --help behave as with a single fs.Parse.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		if endedByTerminator(fs, args[:len(args)-len(rest)]) {
			return append(positional, rest...), nil
		}
		// Parse stopped at a positional argument, which is rest[0].
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

// endedByTerminator reports whether the arguments fs.Parse consumed, consumed,
// end with the "--" terminator. fs.Parse drops the terminator, so it cannot be
// told from a "--" that is the value of the flag before it (-o --) by looking at
// what is left: the consumed arguments are walked flag by flag instead, with the
// two rules flag.FlagSet.parseOne uses to decide that a flag takes the next
// argument (no "=" in it, and the value is not a bool flag). Review ledger R-277.
func endedByTerminator(fs *flag.FlagSet, consumed []string) bool {
	for i := 0; i < len(consumed); i++ {
		arg := consumed[i]
		if arg == "--" {
			// At a flag position. Parse stops there, so it is the last one consumed.
			return i == len(consumed)-1
		}
		// Every other consumed argument is a flag: Parse stopped at the first
		// positional one. A flag that is not a bool and has no "=" takes the next
		// argument as its value, which may be "--".
		name := strings.TrimLeft(arg, "-")
		if strings.Contains(name, "=") {
			continue
		}
		if f := fs.Lookup(name); f != nil && !isBoolFlag(f) {
			i++
		}
	}
	return false
}

func isBoolFlag(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}
