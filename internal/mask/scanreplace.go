package mask

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"mysqldance/internal/scan"
	"mysqldance/internal/sqlvalue"
)

// scanReplaceTransform replaces the parts of a free-text value that a scan rule
// finds (B-188): the e-mail address or the telephone number in a comment, with
// the text around it kept. The rules are the ones `mysqldance scan` uses, from a
// gitleaks-compatible file (config) or the rule sets of the program (builtin).
//
// What is replaced is the secret the scan reports (Match: the secretGroup, else
// the first non-empty group, else the whole match; a rule that has only a path
// gives the whole value). Ranges that overlap or touch are one range. Each range
// is replaced the way hash_keep_shape replaces a value (the class of every
// character and the length in bytes stay), with a key of the name and the
// version of scan_replace, so the same text gives the same output in any column.
// A match that is allowed (an allowlist) is left as it is.
//
// The detection is a guide, not a guarantee: a value that no rule describes, and
// a match that an allowlist let through, stay in the output. It BreaksKeys and is
// UniqueChecked for the same reason as hash_keep_shape: two values can give one
// output, and the length is kept, so a collision is an error and never makes the
// output longer.
var scanReplaceTransform = Transform{
	Name: "scan_replace",
	Args: []ArgDef{
		{Name: "config", Kind: ArgString},
		{Name: "builtin", Kind: ArgStringList},
	},
	Types:         shapeTypes,
	Version:       1,
	NeedsSalt:     true,
	BreaksKeys:    true,
	UniqueChecked: true,
	NoDomain:      true,
	OwnHits:       true,
	Partial:       true,
	Build:         buildScanReplace,
}

// The readers of scan rules; variables so that the tests can count the loads.
var (
	loadScanConfig    = scan.Load
	builtinScanConfig = scan.WithBuiltin
)

// scanConfigs holds the scan rules that one call of Resolve has read, so that
// many columns with the same config or builtin read them once. It is not kept
// for the next call, which reads the files again. A *scan.Config is not changed
// after it is read, so the columns share it. Only what was read without an error
// is held. A nil *scanConfigs reads every time.
type scanConfigs struct {
	files    map[string]*scan.Config // by configKey
	builtins map[string]*scan.Config // by the list of names, in its order
}

func (s *scanConfigs) file(path string) (*scan.Config, error) {
	if s == nil {
		return loadScanConfig(path)
	}
	key, err := configKey(path)
	if err != nil {
		// The read reports what is wrong with the path.
		return loadScanConfig(path)
	}
	return cached(&s.files, key, func() (*scan.Config, error) { return loadScanConfig(path) })
}

func (s *scanConfigs) builtin(names []string) (*scan.Config, error) {
	if s == nil {
		return builtinScanConfig(names...)
	}
	// Quoted, so that a name with a separator in it is not taken for two names.
	return cached(&s.builtins, fmt.Sprintf("%q", names), func() (*scan.Config, error) { return builtinScanConfig(names...) })
}

func cached(m *map[string]*scan.Config, key string, read func() (*scan.Config, error)) (*scan.Config, error) {
	if cfg, ok := (*m)[key]; ok {
		return cfg, nil
	}
	cfg, err := read()
	if err != nil {
		return nil, err
	}
	if *m == nil {
		*m = map[string]*scan.Config{}
	}
	(*m)[key] = cfg
	return cfg, nil
}

// configKey is the absolute path, without symbolic links, of the file that path
// opens.
//
// Windows makes a path full and removes its ".." before it follows any link, and
// filepath.Abs does the same there. That also covers a path such as `\dir\a` or
// `C:a`, which is not absolute but is not relative to the working directory
// either.
//
// Elsewhere nothing may clean the path before its links are resolved, because
// "link/.." is not the directory that holds link. So a relative path is put
// after the resolved working directory as it is, not with filepath.Join or Abs:
// the working directory may itself be named through a link ($PWD).
func configKey(path string) (string, error) {
	if runtime.GOOS == "windows" {
		full, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(full)
	}
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if wd, err = filepath.EvalSymlinks(wd); err != nil {
			return "", err
		}
		path = wd + string(filepath.Separator) + path
	}
	return filepath.EvalSymlinks(path)
}

// joinRuleDir joins a file named by a rule to the directory of the rule file
// (Rules.Dir) without cleaning the path, as the system opens it: a ".." after a
// link is the parent of the directory the link points at, not of the link
// (B-294). Windows folds ".." before it follows a link, so filepath.Join is
// right there.
func joinRuleDir(dir, name string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, name)
	}
	sep := string(filepath.Separator)
	if dir == "" || strings.HasSuffix(dir, sep) {
		return dir + name
	}
	return dir + sep + name
}

// scanConfigOf reads the rules of a scan_replace rule: the file config, relative
// to the directory of the rule file, or the rule sets of builtin. Exactly one of
// the two must be given.
func scanConfigOf(c BuildContext) (*scan.Config, error) {
	file, _ := c.Args["config"].(string)
	sets, _ := c.Args["builtin"].([]string)
	switch {
	case file != "" && len(sets) > 0:
		return nil, errors.New("transform \"scan_replace\" takes config or builtin, not both")
	case file == "" && len(sets) == 0:
		return nil, fmt.Errorf("transform \"scan_replace\" needs config (a gitleaks-compatible TOML file) or builtin (a list of built-in rule sets: %v)", scan.BuiltinNames())
	case len(sets) > 0:
		cfg, err := c.scans.builtin(sets)
		if err != nil {
			return nil, fmt.Errorf("scan_replace builtin: %w", err)
		}
		return cfg, nil
	}
	path := file
	if !filepath.IsAbs(path) {
		path = joinRuleDir(c.Dir, path)
	}
	cfg, err := c.scans.file(path)
	if err != nil {
		return nil, fmt.Errorf("scan_replace config %q: %w", file, err)
	}
	return cfg, nil
}

func buildScanReplace(c BuildContext) (Func, error) {
	if len(c.Key) == 0 {
		return nil, fmt.Errorf("transform %q needs a salt", "scan_replace")
	}
	cfg, err := scanConfigOf(c)
	if err != nil {
		return nil, err
	}
	if c.log != nil {
		// The scan.Config of scanConfigs is shared by the rules of this
		// Resolve, so set the logger on a copy.
		cfg = cfg.WithLogger(c.log)
	}
	// Copy what the Func needs, so that it does not keep all of c alive.
	charset := c.Column.CharacterSet
	wideOK := wideCharset(charset)
	pool := newShapePool(c.Key)
	name := c.Column.Name
	path := c.Database + "." + c.Table + "." + name
	return func(in Input) (sqlvalue.Value, error) {
		if in.Value.IsNull() {
			return in.Value, nil
		}
		raw := in.Value.Bytes()
		if len(raw) == 0 {
			return in.Value, nil
		}
		if !utf8.Valid(raw) {
			return sqlvalue.Value{}, fmt.Errorf("a value of column %q is not valid UTF-8, so it cannot be scanned", name)
		}
		ranges := secretRanges(cfg.Scan(path, string(raw)))
		if len(ranges) == 0 {
			return in.Value, nil
		}
		st := pool.Get().(*shapeState)
		defer pool.Put(st)
		out := make([]byte, 0, len(raw))
		last := 0
		for _, r := range ranges {
			out = append(out, raw[last:r[0]]...)
			part, err := st.shape(raw[r[0]:r[1]], wideOK)
			if err != nil {
				if errors.Is(err, errShapeCharset) {
					return sqlvalue.Value{}, fmt.Errorf("a value of column %q has a character other than ASCII in a part to replace, but the character set %s of the column is not known to hold the characters that would replace it (only utf8mb4, utf8mb3 and utf8 are)", name, charset)
				}
				return sqlvalue.Value{}, fmt.Errorf("column %q: %w", name, err)
			}
			out = append(out, part...)
			last = r[1]
		}
		out = append(out, raw[last:]...)
		if in.Hit != nil {
			*in.Hit = true
		}
		return sqlvalue.NewValue(in.Value.Type(), out, false), nil
	}, nil
}

// secretRanges returns the byte ranges [start, end) of the matches, in order, with
// the ranges that overlap or touch joined into one. A match with no length has no
// range.
func secretRanges(ms []scan.Match) [][2]int {
	rs := make([][2]int, 0, len(ms))
	for _, m := range ms {
		if m.Length > 0 {
			rs = append(rs, [2]int{m.Start, m.Start + m.Length})
		}
	}
	slices.SortFunc(rs, func(a, b [2]int) int {
		return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1]))
	})
	var out [][2]int
	for _, r := range rs {
		if n := len(out); n > 0 && r[0] <= out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], r[1])
			continue
		}
		out = append(out, r)
	}
	return out
}
