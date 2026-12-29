package dump

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
)

// markerScanBytes is how much of the head of a schema file is searched for the
// masked-output line (B-175). The line follows the header settings, a few lines
// from the top.
const markerScanBytes = 4096

// previousMarker reads the earlier schema file at path and returns its
// masked-output line ("" when the file has none). A JSON Lines schema file
// holds the marker as its "masked" object (B-299), which is turned back into
// the line form for comparison. ok is false when there is no file, or it cannot
// be read: that is not a difference to warn about. A ".gz" file is read through
// gzip.
func previousMarker(path string) (line string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", false
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}
	if strings.HasSuffix(strings.TrimSuffix(path, ".gz"), ".json") {
		return previousJSONMarker(r)
	}
	head, err := io.ReadAll(io.LimitReader(r, markerScanBytes))
	if err != nil && len(head) == 0 {
		return "", false
	}
	for l := range bytes.SplitSeq(head, []byte("\n")) {
		if s := string(l); strings.HasPrefix(s, mask.MarkerPrefix) {
			return s, true
		}
	}
	return "", true
}

// previousJSONMarker reads a JSON Lines schema file and returns its marker line
// ("" when it has no "masked" key). ok is false when the file is not a JSON
// document or its masked object is not of the expected form (B-299).
func previousJSONMarker(r io.Reader) (string, bool) {
	var doc struct {
		Masked *struct {
			Rules string `json:"rules"`
			Salt  string `json:"salt"`
		} `json:"masked"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return "", false
	}
	if doc.Masked == nil {
		return "", true
	}
	if doc.Masked.Rules == "" || doc.Masked.Salt == "" {
		return "", false
	}
	return mask.MarkerLine(doc.Masked.Rules, doc.Masked.Salt), true
}

// previousSchemaMarker returns the earlier marker of db, reading this run's
// schema file (the schema file name in current) or, when that file is not
// there, the schema files of the earlier dump of any format or target, with or
// without ".gz" (B-299): the SQL schema file, the JSON Lines schema file, and
// the single D1 file of --target d1. ok is false when no earlier schema file
// can be read.
func previousSchemaMarker(dir string, plan *naming.Plan, current string) (string, bool) {
	path := filepath.Join(dir, current)
	if line, ok := previousMarker(path); ok {
		return line, true
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	for _, earlier := range []string{plan.SchemaFile(), plan.OtherSchemaFile(), plan.D1File()} {
		name := strings.TrimSuffix(earlier, ".gz")
		for _, candidate := range []string{name, name + ".gz"} {
			if candidate == current {
				continue
			}
			if line, ok := previousMarker(filepath.Join(dir, candidate)); ok {
				return line, true
			}
		}
	}
	return "", false
}

// warnMarkerChange compares the masked-output line of this run with the one in
// the schema file of each database from the earlier dump, which is still in
// place, and logs one warning when any differs (a file without a line differs
// too): the rules or the salt changed, or the earlier dump was not masked, so
// every row of the output differs from before. An earlier dump of the other
// format or target is compared when --format or --target was switched
// (B-299). A database with no earlier schema file, or one that cannot be read,
// is not compared. It never
// fails the run, and the warning holds only the lines (the hash of the rules
// and the fingerprint of the salt), never a value or the salt. An archive
// replaces its file whole and is not compared.
func warnMarkerChange(log *slog.Logger, opt Options, mark string, plans map[string]*naming.Plan) {
	if mark == "" || opt.Archive {
		return
	}
	for _, db := range opt.DBs {
		plan := plans[db]
		if plan == nil {
			continue
		}
		file := plan.SchemaFile()
		if suffix := singleFileSuffix(opt.Writer); suffix != "" {
			file = plan.SingleFile(suffix)
		}
		prev, ok := previousSchemaMarker(opt.OutDir, plan, file)
		if !ok || prev == mark {
			continue
		}
		if prev == "" {
			prev = "none"
		}
		log.Warn("the masking of the output directory differs from the earlier dump: every row of the output changes (the rules or the salt are not those of the earlier dump, or it was not masked)",
			"database", db, "earlier", prev, "now", mark)
		return
	}
}
