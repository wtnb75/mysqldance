package dump

import (
	"bytes"
	"compress/gzip"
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

// previousMarker reads the head of the schema file at path and returns the
// masked-output line in it ("" when the file has none). ok is false when there
// is no file, or it cannot be read: that is not a difference to warn about. A
// ".gz" file is read through gzip.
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

// warnMarkerChange compares the masked-output line of this run with the one in
// the schema file of each database from the earlier dump, which is still in
// place, and logs one warning when any differs (a file without a line differs
// too): the rules or the salt changed, or the earlier dump was not masked, so
// every row of the output differs from before. A database with no earlier
// schema file, or one that cannot be read, is not compared. It never fails the
// run, and the warning holds only the lines (the hash of the rules and the
// fingerprint of the salt), never a value or the salt. An archive replaces its
// file whole and is not compared.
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
		prev, ok := previousMarker(filepath.Join(opt.OutDir, file))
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
