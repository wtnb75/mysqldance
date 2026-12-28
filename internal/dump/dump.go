// Package dump writes the dump files of one or more databases into a flat
// output directory, or into one tar archive of the same files.
package dump

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mysqldance/internal/datafile"
	"mysqldance/internal/extsort"
	"mysqldance/internal/finding"
	"mysqldance/internal/gitgen"
	"mysqldance/internal/latin1"
	"mysqldance/internal/mask"
	"mysqldance/internal/naming"
	"mysqldance/internal/schemafile"
	"mysqldance/internal/source"
	"mysqldance/internal/sqlvalue"
	"mysqldance/internal/writer"
)

// Options configures a dump run.
type Options struct {
	Source source.Config
	DBs    []string
	OutDir string
	// Data configures the default MySQL writer; it is ignored when Writer is
	// set.
	Data datafile.Options
	// KeepDefiner keeps the DEFINER clause of views, routines, events and
	// triggers in the default MySQL writer (--definer=keep). Like Data, it
	// cannot be combined with Writer.
	KeepDefiner bool
	// SQLSecurityInvoker writes views and routines with SQL SECURITY INVOKER
	// in the default MySQL writer (--sql-security=invoker). Like Data, it
	// cannot be combined with Writer.
	SQLSecurityInvoker bool
	// NoTransaction writes the data files of the default MySQL writer without
	// START TRANSACTION and COMMIT (--no-transaction). Like Data, it cannot be
	// combined with Writer.
	NoTransaction bool
	// Writer renders the dump files; nil means the MySQL writer built from Data.
	Writer writer.Writer
	// FileMode is the exact permission of the output files; 0 means 0666
	// filtered by the umask.
	FileMode os.FileMode
	// DirMode is the exact permission of the output directory when this run
	// creates it; 0 means 0755 filtered by the umask. An existing directory
	// is never changed.
	DirMode os.FileMode
	// SortMemory is about how many bytes of rows a table without a key may hold
	// in memory while it is sorted; past that the sort goes through scratch
	// files in OutDir (with Archive, in the temporary directory next to it). With
	// Source.Jobs above 1, that many tables are sorted at once. 0 means
	// DefaultSortMemory.
	SortMemory int64
	// ExcludeTables lists tables as DB.TABLE (exact names) that are left out: no
	// schema, no data file, no triggers. Run fails before it touches OutDir if one
	// is not a base table of a database in DBs. The data file of such a table from
	// an earlier dump is removed like any other file that is not written again.
	ExcludeTables []string
	// NoDataTables lists tables as DB.TABLE (exact names) that are dumped without
	// rows: the schema, triggers and the rest are output as usual, and the data
	// file has the same content as that of an empty table (the rows are not read).
	// It is checked like ExcludeTables, and a table in both lists is an error. A
	// masking rule for such a table is an error too, and --strict-columns does not
	// ask for a decision on its columns. The data file of an earlier dump is
	// replaced.
	NoDataTables []string
	// Where lists conditions as DB.TABLE=CONDITION that limit the rows dumped of a
	// table (source.Config.Where). A table in ExcludeTables or NoDataTables is an
	// error. The condition is not written to the log or to an error.
	Where []string
	// CaseSafeNames escapes the ASCII upper-case letters of the database and table
	// names in file names too (A -> %41), so names that differ only in case do not
	// collide (see naming.EscapeNameCaseSafe). Off, the file names are unchanged.
	CaseSafeNames bool
	// Gzip (--compress gzip) writes every file as a gzip stream, with ".gz" added
	// to its name. The decompressed contents are those of a run without it. It
	// cannot be combined with Git.
	Gzip bool
	// Archive (--archive tar) makes OutDir the path of a tar file that holds the
	// files a run without it writes into the directory (see archive.go). One
	// rename replaces the earlier archive. It cannot be combined with Git, Gzip or
	// Summary. DirMode applies to the parent directory when this run creates it.
	Archive bool
	// FileWriter, when set, wraps the writer of each output file, given the
	// file's final path; nil writes to the file as is. With Gzip it wraps what
	// takes the compressed bytes. With Archive it wraps each file staged for the
	// archive and the tar itself, whose path is OutDir. Tests use it to inject write failures and to
	// run code at a given point of the run. It is a field rather than a package
	// variable so that tests can run in parallel (R-182).
	FileWriter func(path string, f *os.File) io.Writer
	// Log receives the progress (Info) and the warnings (Warn); nil discards
	// them. A record never carries a row value or a connection string.
	Log *slog.Logger
	// ProgressInterval is how often a "dump progress" record is logged while the
	// tables are read; 0 logs none. It never changes the output files.
	ProgressInterval time.Duration
	// ProgressBar (B-203), when set, is drawn while the tables are read instead of
	// logging "dump progress" records, and ProgressInterval is not used. The
	// caller makes Log write through the bar, so a record never cuts it. It never
	// changes the output files.
	ProgressBar *ProgressBar

	// Mask holds the masking rules (B-166), or nil for none. Every value the
	// rules name is transformed as it is read, so the writers, and the scratch
	// files of a sort, only ever see the transformed row. MaskSalt is the salt a
	// transform may need; nil when none was given. Run checks the rules against
	// the databases before it touches OutDir.
	// Run also reads the masking tags of the column COMMENTs (B-194) and adds
	// their rules to Mask (a nil Mask then holds just those); a rule of Mask for
	// a column wins over its tag.
	Mask     *mask.Rules
	MaskSalt *mask.Salt
	// MaskSaltGiven is set when the salt was asked for with --salt-file. With
	// no rules and no tag to use it, Run refuses the run, which would look
	// masked when nothing was.
	MaskSaltGiven bool
	// MaskContext is the name given with --mask-context (already applied to
	// MaskSalt). It is kept to warn when it has no effect.
	MaskContext string
	// StrictColumns (B-184) makes a column that is output and has no decision
	// (a rule of its own, keep included, or a DB.TABLE.* rule) an error, checked
	// with the rules. It needs Mask.
	StrictColumns bool
	// StrictRules (B-172) makes Run return ErrUnusedRules, after the dump is
	// complete and in place, when a rule did nothing on a table that has rows.
	// It needs Mask. The usage of the rules is logged either way.
	StrictRules bool

	// Latin1As (B-260) lists the columns, as SPEC=ENC with ENC utf8, cp932 or
	// eucjp and a part of SPEC that may be "*", that are declared latin1 and hold
	// text in that encoding (design 14.9.4). Run checks the specs against the
	// databases before it touches OutDir: one that matches no column, names a
	// column that is not latin1, or names one column with two different encodings
	// is an error. The values of the columns are read as their bytes and decoded
	// to the UTF-8 text they are; a value that cannot be decoded is an error. For
	// the MySQL writer the declaration of each column is also rewritten to
	// utf8mb4 (B-127), which Run does only for MySQL 8.0 and 8.4 and refuses
	// elsewhere, and it refuses a column whose rewrite would change the restored
	// data, all before it touches OutDir. The other writers build their own
	// definitions.
	Latin1As []string

	// Latin1AsUTF8 (B-125) is the alias --latin1-as-utf8: each item is a bare
	// DB.TABLE.COLUMN that is read as UTF-8, the same as --latin1-as SPEC=utf8.
	// The checks and the writer behavior are those of Latin1As.
	Latin1AsUTF8 []string

	// Git, when set, records the finished dump as a generation of a git
	// repository in OutDir (see internal/gitgen), and pushes it when Git.Push is
	// set. Run checks the settings before it connects, sets Git.Dir from OutDir and
	// fills an empty Git.Message. The generation is made only after the dump is in
	// place and the run is not failing --strict-rules; a failure of the git step is
	// reported as ErrGeneration and does not undo the dump.
	Git *gitgen.Options

	// Summary (B-131), when set, is called with the difference of the new dump to
	// the files it replaced (design 15). The comparison reads the earlier files
	// and the staged ones before the commit, and only reads: its failure (an
	// earlier file that cannot be read, a canceled context) is a failure before
	// the commit, as any other. The callback is called only after the commit and
	// the removal of the stale files succeeded, so a summary means the directory
	// is in its new state. With nil nothing is compared and no earlier file is
	// opened. The callback must not panic. It runs before the final log record,
	// the --strict-rules verdict and the git generation, and the run waits for
	// it, so a callback that blocks (a write to a reader that has stalled) holds
	// those back. The comparison reads the earlier files and the staged ones once
	// more (and twice for a changed unit) between the last table and the commit,
	// with no progress record, so a large dump takes that much longer.
	Summary func(Summary)

	clock    clock                             // time source of the progress records; the zero value is the real clock
	prog     *progress                         // set by Run; nil without progress records
	maskPlan *mask.Plan                        // set by Run from Mask; nil without rules
	latin1   map[latin1.Column]latin1.Encoding // set by Run from Latin1As and Latin1AsUTF8; nil without specs
	// latin1Flag, set by Run, is the flag an error names for a latin1 read as
	// text: --latin1-as, or --latin1-as-utf8 when only the alias was given.
	latin1Flag string
	// latin1Rewrite, set by Run for the MySQL writer, holds the columns whose
	// declaration is rewritten, by database and table (B-127).
	latin1Rewrite map[string]map[string][]schemafile.ColumnRewrite
}

// latin1Rewrites groups rw by database and table, in the order given. It returns
// nil for none.
func latin1Rewrites(rw []latin1.Rewrite) map[string]map[string][]schemafile.ColumnRewrite {
	if len(rw) == 0 {
		return nil
	}
	out := map[string]map[string][]schemafile.ColumnRewrite{}
	for _, r := range rw {
		if out[r.DB] == nil {
			out[r.DB] = map[string][]schemafile.ColumnRewrite{}
		}
		out[r.DB][r.Table] = append(out[r.DB][r.Table], schemafile.ColumnRewrite{Column: r.Column.Column, Type: r.Type, From: r.From, To: r.To})
	}
	return out
}

// latin1Set returns the columns as a map to their encoding, or nil for none.
func latin1Set(cols []latin1.Resolved) map[latin1.Column]latin1.Encoding {
	if len(cols) == 0 {
		return nil
	}
	set := make(map[latin1.Column]latin1.Encoding, len(cols))
	for _, c := range cols {
		set[c.Column] = c.Encoding
	}
	return set
}

// utf8Catalog makes the columns in set utf8mb4 in cat, the catalog the masking
// rules are checked against, in place. MaskCatalog builds fresh column slices on
// each call, so nothing else shares them (R-285). It is the catalog side of
// markLatin1.
func utf8Catalog(cat mask.Catalog, set map[latin1.Column]latin1.Encoding) {
	for db, tables := range cat.Databases {
		for _, t := range tables {
			for i, c := range t.Columns {
				if _, ok := set[latin1.Column{DB: db, Table: t.Name, Column: c.Name}]; ok {
					t.Columns[i].CharacterSet = "utf8mb4"
				}
			}
		}
	}
}

// utf8Defs makes the columns of db that are in set utf8mb4 in defs, the
// definitions the writer builds a schema from: it bounds the size of an index by
// the character set, and these columns hold UTF-8 of up to four bytes a
// character. A column slice is copied when something changes. It is the writer
// side of markLatin1.
func utf8Defs(defs map[string]source.TableDef, set map[latin1.Column]latin1.Encoding, db string) {
	for table, d := range defs {
		var cols []source.ColumnDef
		for i, c := range d.Columns {
			if _, ok := set[latin1.Column{DB: db, Table: table, Column: c.Name}]; !ok {
				continue
			}
			if cols == nil {
				cols = slices.Clone(d.Columns)
			}
			cols[i].CharacterSet = "utf8mb4"
		}
		if cols != nil {
			d.Columns = cols
			defs[table] = d
		}
	}
}

// checkLatin1Rewrite decides how the declarations of cols change for the MySQL
// writer and checks that the change is safe (B-127), with cat as the catalog
// before the columns are made utf8mb4.
func checkLatin1Rewrite(ctx context.Context, snap *source.Snapshot, dbs []string, cols []latin1.Column, cat mask.Catalog) (map[string]map[string][]schemafile.ColumnRewrite, error) {
	details, err := snap.Latin1Details(ctx, dbs)
	if err != nil {
		return nil, err
	}
	rw, err := latin1.CheckRewrite(cols, cat, details)
	if err != nil {
		return nil, err
	}
	return latin1Rewrites(rw), nil
}

// markLatin1 returns cols with Latin1Encoding set on the columns of table in
// set. The slice is the catalog's, which later reads share, so it is copied when
// something changes; a table without a marked column gets cols back as it is.
func markLatin1(set map[latin1.Column]latin1.Encoding, db, table string, cols []sqlvalue.Column) []sqlvalue.Column {
	if len(set) == 0 {
		return cols
	}
	var out []sqlvalue.Column
	for i, c := range cols {
		enc, ok := set[latin1.Column{DB: db, Table: table, Column: c.Name}]
		if !ok {
			continue
		}
		if out == nil {
			out = slices.Clone(cols)
		}
		out[i].Latin1Encoding = string(enc)
		// The masks decide what a column may hold from its character set, and the
		// value they get is UTF-8 text.
		out[i].CharacterSet = "utf8mb4"
	}
	if out == nil {
		return cols
	}
	return out
}

// DefaultSortMemory is the SortMemory used when none is set.
const DefaultSortMemory = 64 << 20

// sortMemoryOrDefault returns DefaultSortMemory for a SortMemory that is not
// positive: a negative limit would spill after every row.
func sortMemoryOrDefault(n int64) int64 {
	if n <= 0 {
		return DefaultSortMemory
	}
	return n
}

// Run dumps every database in opt.DBs into opt.OutDir, creating the
// directory if needed. For each database it validates all output file names,
// then writes the schema file and one data file per table under temporary
// names. Only when every database has been written are the files renamed into
// place and the files of earlier dumps that were not written again removed, so
// a failure before that leaves the previous dump untouched. Other files are
// left alone. With opt.Archive the same files go into one tar instead, which
// replaces the file at opt.OutDir by one rename (see commitTar).
func Run(ctx context.Context, opt Options) (err error) {
	if opt.OutDir == "" {
		return errors.New("no output directory")
	}
	if len(opt.DBs) == 0 {
		return errors.New("no database to dump")
	}
	if opt.StrictColumns && opt.Mask == nil {
		return errors.New("StrictColumns needs Mask")
	}
	if opt.StrictRules && opt.Mask == nil {
		return errors.New("StrictRules needs Mask")
	}
	// Compressed files do not delta in git.
	if opt.Gzip && opt.Git != nil {
		return errors.New("Options.Gzip cannot be combined with Options.Git")
	}
	latin1Specs, err := latin1.ParseUTF8Specs(opt.Latin1AsUTF8)
	if err != nil {
		return fmt.Errorf("--latin1-as-utf8: %w", err)
	}
	if specs, err := latin1.ParseSpecs(opt.Latin1As); err != nil {
		return fmt.Errorf("--latin1-as: %w", err)
	} else {
		latin1Specs = append(latin1Specs, specs...)
	}
	// The flag an error names: the old spelling when only the alias was given,
	// so its messages stay the same.
	latin1Flag := "--latin1-as"
	if len(opt.Latin1As) == 0 {
		latin1Flag = "--latin1-as-utf8"
	}
	opt.latin1Flag = latin1Flag
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.Writer == nil {
		opt.Writer = writer.NewMySQL(opt.Data).WithKeepDefiner(opt.KeepDefiner).WithSQLSecurityInvoker(opt.SQLSecurityInvoker).
			WithTransaction(!opt.NoTransaction)
	} else if opt.Data != (datafile.Options{}) || opt.KeepDefiner || opt.SQLSecurityInvoker || opt.NoTransaction {
		return errors.New("Options.Data, Options.KeepDefiner, Options.SQLSecurityInvoker and Options.NoTransaction configure the default writer and cannot be combined with Options.Writer")
	}
	// A value read as UTF-8 under a column that stays latin1 turns into "?" on
	// restore (design 14), so the MySQL writer rewrites the declarations (B-127).
	_, rewriteSchema := opt.Writer.(*writer.MySQL)
	rewriteSchema = rewriteSchema && len(latin1Specs) > 0
	if opt.Archive && (opt.Git != nil || opt.Gzip || opt.Summary != nil) {
		return errors.New("option Archive cannot be combined with Git, Gzip or Summary")
	}
	if isJSONL(opt.Writer) {
		// The combinations are refused before anything connects or touches
		// OutDir, as the usage checks of the command do (B-256).
		if opt.Gzip || opt.Archive || opt.Summary != nil {
			return errors.New("the JSON Lines writer cannot be combined with Gzip, Archive or Summary")
		}
		if opt.Mask != nil || opt.MaskSalt != nil || opt.MaskSaltGiven || opt.MaskContext != "" || opt.StrictColumns || opt.StrictRules {
			return errors.New("the JSON Lines writer cannot be combined with masking")
		}
	}
	// The git settings are checked before anything connects or touches OutDir: a
	// directory that cannot hold generations is a usage error, not a dump that
	// is written and then cannot be recorded.
	var gitOpt *gitgen.Options
	if opt.Git != nil {
		g := gitOptions(opt, time.Now())
		if err := gitgen.Preflight(ctx, g); err != nil {
			return gitPreflightError{err}
		}
		gitOpt = &g
	}
	// A directory is never replaced by an archive, nor a file by a directory.
	if err := CheckOutput(opt.OutDir, opt.Archive); err != nil {
		return err
	}
	// filepath.Dir and Join read ".." as text while the system follows a symlink
	// before it, so every step has to be given the same cleaned path.
	if opt.Archive {
		opt.OutDir = filepath.Clean(opt.OutDir)
	}
	// One connection and one transaction for all databases, so they all
	// come from the same point in time. Open comes before anything touches the
	// output directory: it checks the settings and every database (existence,
	// not a system database), so a bad one leaves the directory as it was,
	// not even created or swept.
	cfg := opt.Source
	cfg.Log = opt.Log
	cfg.ExcludeTables = opt.ExcludeTables
	cfg.NoDataTables = opt.NoDataTables
	cfg.Where = opt.Where
	// The stage only holds settings until a file is made, so it can exist before
	// Open; the sort of a table without a key makes its scratch files through it.
	st := &stage{dir: opt.OutDir, mode: opt.FileMode, gzip: opt.Gzip, wrap: opt.FileWriter}
	if opt.Archive {
		st.dir, st.noSync = archiveTempDir(opt.OutDir), true
	}
	cfg.SortFile, cfg.SortMemory = st.newScratch, sortMemoryOrDefault(opt.SortMemory)
	snap, err := source.Open(ctx, cfg, opt.DBs...)
	if err != nil {
		// Open covers every database (system-database check, existence,
		// lock decision), so the error is not attributed to the first one;
		// a "not found" error names its database itself (R-008).
		return err
	}
	// Once: an archive ends the snapshot before its commit.
	closeSnap := sync.OnceValue(snap.Close)
	defer func() { err = errors.Join(err, closeSnap()) }()
	// The rewrite is known to read the column lines of SHOW CREATE TABLE right only
	// on MySQL 8.0 and 8.4 (design 14.8), so another server is refused here, before
	// the output directory is touched.
	if rewriteSchema && !snap.Latin1RewriteSupported() {
		return fmt.Errorf("%s with --target mysql rewrites the schema, which is supported only for MySQL 8.0 and 8.4 (not 5.7, 5.6, 5.5, MariaDB, TiDB, 8.1 to 8.3 or 9.x); use --target sqlite, postgres, cockroachdb or d1, or another server", latin1Flag)
	}
	// The rules and the latin1 specs are checked against the databases before the
	// output directory is touched, so a wrong one leaves it as it was.
	tags, err := snap.MaskTags(ctx, opt.DBs)
	if err != nil {
		return err
	}
	if opt.Mask != nil || len(tags) > 0 || len(latin1Specs) > 0 {
		var cat mask.Catalog
		if cat, err = snap.MaskCatalog(ctx, opt.DBs); err != nil {
			return err
		}
		if len(tags) > 0 {
			merged, err := mask.WithTags(opt.Mask, tags, cat, mask.DefaultRegistry(), opt.Log)
			if err != nil {
				return fmt.Errorf("mask rules: %w", err)
			}
			// Tags that are all for tables with no rows in the output add nothing:
			// without a rules file the run is then not a masked one.
			if opt.Mask != nil || len(merged.Entries) > 0 {
				if isJSONL(opt.Writer) {
					return errors.New("the JSON Lines writer cannot be combined with masking tags (@mask:) in column comments")
				}
				opt.Mask = merged
			}
		}
		if len(latin1Specs) > 0 {
			resolved, err := latin1.Resolve(latin1Specs, cat)
			if err != nil {
				return fmt.Errorf("%s: %w", latin1Flag, err)
			}
			opt.latin1 = latin1Set(resolved)
			if rewriteSchema {
				cols := make([]latin1.Column, len(resolved))
				for i, r := range resolved {
					cols[i] = r.Column
				}
				if opt.latin1Rewrite, err = checkLatin1Rewrite(ctx, snap, opt.DBs, cols, cat); err != nil {
					return fmt.Errorf("%s: %w", latin1Flag, err)
				}
			}
			utf8Catalog(cat, opt.latin1)
		}
		if opt.Mask != nil {
			if opt.maskPlan, err = resolveMask(opt, cat); err != nil {
				return err
			}
			// The rows are looked at in the snapshot they are dumped from, before the
			// output directory is touched (B-222).
			if err := snap.CheckFoldedKeys(ctx, opt.Mask.FoldedKeys(cat, mask.DefaultRegistry())); err != nil {
				return err
			}
			opt.Log.Info("masking rows", "rules", len(opt.Mask.Entries))
		}
	}
	if opt.MaskContext != "" && !opt.maskPlan.UsesKey() {
		opt.Log.Warn("--mask-context does not change any value: no rule or masking tag uses the salt (only the salt fingerprint in the masked-output marker depends on it)")
	}
	if opt.MaskSaltGiven && opt.Mask == nil {
		return errors.New("--salt-file needs --mask-rules or a masking tag (@mask:) in a column COMMENT")
	}
	// Every file of a masked run says so (B-175). A run without rules passes "",
	// which resets a writer that an earlier run marked.
	mark := ""
	if opt.Mask != nil {
		mark = mask.Marker(opt.Mask, opt.MaskSalt)
	}
	if m, ok := opt.Writer.(writer.Marked); ok {
		m.SetMarker(mark)
	} else if mark != "" {
		return errors.New("masking: the writer cannot mark its files as masked")
	}
	// For an archive the directory of the run is the one that holds it.
	outDir := opt.OutDir
	if opt.Archive {
		outDir = filepath.Dir(opt.OutDir)
	}
	if err := prepareOutDir(outDir, opt.DirMode); err != nil {
		return err
	}
	// The lock comes before anything in the directory is touched: sweepTemps
	// would delete the temporary files of a run that is still going (R-012).
	lock := lockOutDir
	if opt.Archive {
		lock = lockArchive
	}
	unlock, err := lock(opt.OutDir)
	if err != nil {
		return err
	}
	defer func() {
		// The lock file is empty, so a failed close loses nothing; it must not
		// turn a committed dump into a failed run.
		if uerr := unlock(); uerr != nil {
			opt.Log.Warn("could not release the output lock", "error", uerr)
		}
	}()
	runStart := time.Now()
	if opt.Archive {
		if err := prepareArchiveTemp(opt.Log, st.dir); err != nil {
			return err
		}
	} else if err := sweepTemps(opt.Log, opt.OutDir); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, st.discard())
		if !opt.Archive {
			return
		}
		// Empty by now, unless discard failed.
		if rerr := os.Remove(st.dir); rerr != nil {
			opt.Log.Warn("could not remove the temporary directory", "error", rerr)
		}
	}()
	// A failed or canceled run stops the ticker too; the normal end stops it
	// before "dump finished" (stop is idempotent).
	if opt.ProgressBar != nil {
		opt.prog = startProgressBar(ctx, opt.ProgressBar, opt.clock)
	} else {
		opt.prog = startProgress(ctx, opt.Log, opt.ProgressInterval, opt.clock)
	}
	defer opt.prog.stop()
	// Lower-cased output file name -> what it was generated for, across the
	// whole run, so names that differ only in case are rejected.
	seen := map[string]string{}
	// The file names of each database, for finding its files of earlier dumps.
	plans := map[string]*naming.Plan{}
	// What the constraints files need of each database (see writeConstraints).
	cw, hasConstraints := opt.Writer.(writer.ConstraintWriter)
	schemas := map[string]writer.Schema{}
	// The totals of all databases, for the summary at the end of the run.
	var all dbTotals
	for i, db := range opt.DBs {
		if i > 0 {
			if err := snap.Use(ctx, db); err != nil {
				return fmt.Errorf("database %q: %w", db, err)
			}
		}
		opt.Log.Info("dumping database", "database", db)
		start := time.Now()
		var tot dbTotals
		schema, err := dumpDB(ctx, opt, snap, db, seen, st, plans, &tot)
		if err != nil {
			return fmt.Errorf("database %q: %w", db, err)
		}
		if hasConstraints {
			schemas[db] = writer.Schema{DB: db, Tables: schema.Tables, Defs: schema.Defs, Warn: schema.Warn}
		}
		// The files are staged, not yet in place: that is the last step of the run.
		opt.Log.Info("database dumped", "database", db, "tables", tot.tables,
			"rows", tot.rows, "bytes", tot.bytes, "files", tot.files, "duration", time.Since(start))
		all.add(tot)
	}
	if hasConstraints {
		if err := writeConstraints(opt, cw, schemas, plans, st); err != nil {
			return err
		}
	}
	// The schema files of the earlier dump are still in place.
	warnMarkerChange(opt.Log, opt, mark, plans)
	// Everything was read and written. From here on the output directory
	// changes, so stop only for a cancel that arrived before this point.
	if err := ctx.Err(); err != nil {
		return err
	}
	// The dump may have taken long, so check the owned names again before the
	// first rename. An archive owns no names in a directory; commitTar checks its
	// own path.
	if !opt.Archive {
		for _, db := range opt.DBs {
			if _, err := ownedEntries(opt.OutDir, plans[db]); err != nil {
				return fmt.Errorf("database %q: %w", db, err)
			}
		}
	}
	// The earlier files are replaced by the commit, so the comparison comes first.
	var sum Summary
	if opt.Summary != nil {
		if sum, err = summarize(ctx, opt.OutDir, opt.DBs, plans, st.files); err != nil {
			return fmt.Errorf("summary: %w", err)
		}
	}
	commit := st.commit
	if opt.Archive {
		// Putting the tar together takes as long as the data is large, and nothing
		// more is read: end the snapshot first, so a global read lock does not stay
		// for that time. Its error is not lost: the deferred call returns it again,
		// so, as for the directory, the complete dump is put in place and the run
		// fails.
		_ = closeSnap()
		commit = func() error { return st.commitTar(ctx, opt.OutDir) }
	}
	if err := commit(); err != nil {
		return err
	}
	written := map[string]bool{}
	for _, f := range st.files {
		written[filepath.Base(f.final)] = true
	}
	// An archive is replaced whole, so no file of an earlier dump is left.
	if !opt.Archive {
		for _, db := range opt.DBs {
			if err := removeStale(opt.Log, opt.OutDir, db, plans[db], written); err != nil {
				return fmt.Errorf("database %q: %w", db, err)
			}
		}
	}
	// The bar stops here, not after the last table: B-203 fixes it to the end of
	// the run, where the progress records end too (review ledger R-211).
	opt.prog.stop()
	// After the bar, so what the callback prints is not drawn over by it.
	if opt.Summary != nil {
		opt.Summary(sum)
	}
	// Only a dump that is in place is judged: a failure above returns its own
	// error and hides nothing behind a rule that missed. The error comes after
	// "dump finished" on purpose: the files are in place, and the exit code, not
	// that record, is the verdict of --strict-rules (B-172).
	usageErr := reportMaskUsage(opt.Log, opt.maskPlan, opt.StrictRules)
	// The last record of a successful run: the files are in place and the stale
	// ones are gone. Run fails on an empty opt.DBs, so there is always a database.
	opt.Log.Info("dump finished", "databases", len(opt.DBs), "tables", all.tables,
		"rows", all.rows, "bytes", all.bytes, "files", all.files, "duration", time.Since(runStart))
	if gitOpt == nil {
		return usageErr
	}
	// A run that fails --strict-rules has a complete dump, but it is reported as
	// a failure, so it is not recorded as a generation.
	if usageErr != nil {
		opt.Log.Info("git generation skipped", "reason", "strict-rules")
		return usageErr
	}
	if err := recordGeneration(ctx, *gitOpt, written); err != nil {
		return fmt.Errorf("%w: %w", ErrGeneration, err)
	}
	return nil
}

// ErrGeneration wraps the failure of the git step. The dump itself is complete
// and in place when it is returned.
var ErrGeneration = errors.New("git generation failed")

// gitOptions completes a copy of opt.Git for this run. The generation is named
// for the day the run started (started), not the day the dump ended, so a run
// that crosses midnight UTC does not take the next day's branch; a clock the
// caller set is kept. The caller's options are not changed.
func gitOptions(opt Options, started time.Time) gitgen.Options {
	g := *opt.Git
	g.Dir = opt.OutDir
	g.DirMode = gitDirMode(opt.FileMode)
	if g.Message == "" {
		g.Message = defaultGitMessage(opt.DBs)
	}
	if g.Log == nil {
		g.Log = opt.Log
	}
	if g.Now == nil {
		g.Now = func() time.Time { return started }
	}
	return g
}

// gitDirMode is the most permission the .git directory may have, given the
// --file-mode of the files: git keeps copies of them that would otherwise follow
// the umask and could be more readable than the files. The owner keeps full
// access. Group and others get access only if they may read the files: then
// they may enter the directory (r gives x) and keep w if the files have it. A
// class that cannot read the files gets nothing, whatever other bits it has,
// since a bare x would still let it open an object whose name it knows. Zero,
// the default file mode, which already follows the umask, limits nothing.
func gitDirMode(fileMode os.FileMode) os.FileMode {
	if fileMode == 0 {
		return 0
	}
	dir := os.FileMode(0o700)
	for _, shift := range []uint{3, 0} {
		bits := (fileMode.Perm() >> shift) & 0o7
		if bits&0o4 != 0 {
			dir |= (bits | 0o1) << shift
		}
	}
	return dir
}

// ErrGitPreflight marks a refusal of the git settings before anything was read or
// written: no dump was started, so it is not a failed dump.
var ErrGitPreflight = errors.New("git preflight failed")

// gitPreflightError carries the reason as it is, and matches ErrGitPreflight, so
// the record that names the failure does not repeat its name in the text.
type gitPreflightError struct{ error }

func (e gitPreflightError) Unwrap() error { return e.error }

func (e gitPreflightError) Is(target error) bool { return target == ErrGitPreflight }

// defaultGitMessage is the commit message when none is given.
func defaultGitMessage(dbs []string) string {
	return "mysqldance: dump " + strings.Join(dbs, " ")
}

// recordGeneration commits the output directory as the day's generation and
// pushes it when asked. written holds the base names of the files of this run.
func recordGeneration(ctx context.Context, g gitgen.Options, written map[string]bool) error {
	names := make([]string, 0, len(written))
	for name := range written {
		names = append(names, name)
	}
	slices.Sort(names)
	res, err := gitgen.Commit(ctx, g, names)
	if err != nil {
		return err
	}
	if g.Push {
		// The new generations are sent first, so a failed push leaves the old ones
		// on the remote.
		if _, err := gitgen.Push(ctx, g); err != nil {
			return err
		}
		if err := gitgen.DeleteRemote(ctx, g, res.Removed); err != nil {
			return err
		}
	}
	return nil
}

// prepareOutDir creates dir if it is missing. A directory it creates gets
// exactly mode (0 = 0755 filtered by the umask); its missing parents always
// get the default. An existing directory is left as it is.
func prepareOutDir(dir string, mode os.FileMode) error {
	dir = filepath.Clean(dir)
	fi, err := os.Stat(dir)
	switch {
	case err == nil:
		if !fi.IsDir() {
			return fmt.Errorf("output path %s is not a directory", dir)
		}
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	// The umask only removes bits, so the directory is never more open than
	// mode, even before the chmod that makes the mode exact.
	if err := os.Mkdir(dir, cmp.Or(mode, 0o755)); err != nil {
		return err
	}
	if mode == 0 {
		return nil
	}
	return os.Chmod(dir, mode)
}

// dbTotals is what the data files of one database hold.
type dbTotals struct {
	tables, files int
	rows, bytes   int64
}

// add adds the totals of another database to t.
func (t *dbTotals) add(o dbTotals) {
	t.tables += o.tables
	t.files += o.files
	t.rows += o.rows
	t.bytes += o.bytes
}

// dumpDB stages the files of db and records its file names in plans. Once every
// table is written it sets tot to the totals of the data files. It runs in
// stages, in this order: read the objects of the database, validate every
// output file name, stage the schema file, the data files, and the other files
// (the constraints file is staged by writeConstraints, once every database is
// read). It returns the schema it read.
func dumpDB(ctx context.Context, opt Options, snap *source.Snapshot, db string, seen map[string]string, st *stage, plans map[string]*naming.Plan, tot *dbTotals) (writer.Schema, error) {
	schema, err := readSchema(ctx, opt, snap, db)
	if err != nil {
		return schema, err
	}
	plan, err := planFiles(opt, db, schema, seen)
	if err != nil {
		return schema, err
	}
	opt.prog.addTables(schema.Tables)
	// Run reads plans only when every database was staged, so a failed
	// planFiles needs no entry.
	plans[db] = plan
	// Refuse owned entries that are not regular files before writing anything.
	if !opt.Archive {
		if _, err := ownedEntries(opt.OutDir, plan); err != nil {
			return schema, err
		}
	}
	if suffix := singleFileSuffix(opt.Writer); suffix != "" {
		if err := writeSingleFile(ctx, opt, snap.Readers(), db, schema, plan, seen, st, tot, suffix); err != nil {
			return schema, err
		}
	} else {
		if err := st.create(filepath.Join(opt.OutDir, plan.SchemaFile()), func(w io.Writer) error {
			return opt.Writer.WriteSchema(w, schema)
		}); err != nil {
			return schema, err
		}
		if _, err := writeTables(ctx, opt, snap.Readers(), db, schema.Tables, plan, seen, st, tot); err != nil {
			return schema, err
		}
	}
	return schema, writeExtraFiles(opt, schema, plan, st)
}

// singleFileSuffix returns the suffix of the one output file of w, or "" when w
// writes a schema file and data files. A single-file writer implements
// writer.SingleFile (Cloudflare D1).
func singleFileSuffix(w writer.Writer) string {
	if sf, ok := w.(writer.SingleFile); ok {
		return sf.SingleFileSuffix()
	}
	return ""
}

// isJSONL reports whether w writes the JSON Lines format (--format jsonl,
// B-256), whose files have their own names: <db>.00-schema.json and
// <db>.10-data.<table>.jsonl.
func isJSONL(w writer.Writer) bool {
	_, ok := w.(writer.JSONLWriter)
	return ok
}

// writeSingleFile stages the one output file of a single-file writer (--target
// d1): the schema, then the INSERT statements of every table in table-name
// order. The schema is written to the staged output file and the data of each
// table to a temporary part file (the tables in parallel); the parts are then
// appended to the output file in table order before the commit, like every
// other staged file (design 24.4, option (a)).
func writeSingleFile[R rowSource](ctx context.Context, opt Options, readers []R, db string, schema writer.Schema, plan *naming.Plan,
	seen map[string]string, st *stage, tot *dbTotals, suffix string) error {
	final := filepath.Join(opt.OutDir, plan.SingleFile(suffix))
	tf, err := st.open(final)
	if err != nil {
		return err
	}
	if err := opt.Writer.WriteSchema(tf.w, schema); err != nil {
		err = fmt.Errorf("write %s: %w", tf.label, err)
		_ = tf.finish(err)
		return err
	}
	parts, err := writeTables(ctx, opt, readers, db, schema.Tables, plan, seen, st, tot)
	if err != nil {
		_ = tf.finish(err)
		return err
	}
	for _, part := range parts {
		if err := appendFile(tf.w, part); err != nil {
			err = fmt.Errorf("write %s: %w", tf.label, err)
			_ = tf.finish(err)
			return err
		}
	}
	if err := tf.finish(nil); err != nil {
		return err
	}
	if fi, err := os.Stat(tf.tmp); err == nil {
		warnD1FileSize(opt.Log, db, final, fi.Size())
	}
	for _, part := range parts {
		if err := st.removeRaw(part); err != nil {
			return err
		}
	}
	return nil
}

// d1MaxFileBytes is the size of a D1 file above which it may not import with
// `wrangler d1 execute --file` (5 GiB; design 24.2).
const d1MaxFileBytes = 5 << 30

// warnD1FileSize warns, without failing the run, when the one D1 file of db is
// over d1MaxFileBytes.
func warnD1FileSize(log *slog.Logger, db, file string, size int64) {
	if size <= d1MaxFileBytes {
		return
	}
	log.Warn("the D1 file is over 5 GiB and may not import with `wrangler d1 execute --file`; leave tables out or split the database",
		"database", db, "file", filepath.Base(file), "bytes", size)
}

// appendFile copies the file at path into w.
func appendFile(w io.Writer, path string) (err error) {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = io.Copy(w, f)
	return err
}

// readSchema reads everything the writer needs to describe db. Objects that
// the writer cannot output are dropped from the result with a warning, rather
// than left out silently.
func readSchema(ctx context.Context, opt Options, snap *source.Snapshot, db string) (writer.Schema, error) {
	createDB, err := snap.CreateDatabase(ctx)
	if err != nil {
		return writer.Schema{}, err
	}
	tables, warnings, err := snap.Tables(ctx)
	if err != nil {
		return writer.Schema{}, err
	}
	for _, w := range warnings {
		logWarning(opt.Log, db, w)
	}
	// Only the MySQL output keeps a foreign key to a left-out table; the other
	// writers leave it out and report that themselves.
	_, keepsForeignKeys := opt.Writer.(*writer.MySQL)
	refWarnings, err := snap.ExcludedRefs(ctx, keepsForeignKeys)
	if err != nil {
		return writer.Schema{}, err
	}
	for _, w := range refWarnings {
		logWarning(opt.Log, db, w)
	}
	views, deps, err := snap.Views(ctx)
	if err != nil {
		return writer.Schema{}, err
	}
	// Every trigger is on a base table, and Tables returns all of them (R-088).
	triggers, err := snap.Triggers(ctx)
	if err != nil {
		return writer.Schema{}, err
	}
	routines, err := snap.Routines(ctx)
	if err != nil {
		return writer.Schema{}, err
	}
	events, err := snap.Events(ctx)
	if err != nil {
		return writer.Schema{}, err
	}
	for _, o := range writer.DropUnsupported(opt.Writer, &triggers, &routines, &events) {
		opt.Log.Warn(o.Message, append([]any{"database", db}, o.Attrs...)...)
	}
	// Only the warning about a database name in a body (B-154) reads the setting,
	// so a database without triggers, routines or events does not ask.
	var foldCase bool
	if len(triggers)+len(routines)+len(events) > 0 {
		if foldCase, err = snap.FoldsTableCase(ctx); err != nil {
			return writer.Schema{}, err
		}
	}
	var defs map[string]source.TableDef
	if opt.Writer.NeedsDefs() {
		if defs, err = snap.Defs(ctx); err != nil {
			return writer.Schema{}, err
		}
		utf8Defs(defs, opt.latin1, db)
		for i := range tables {
			if d, ok := defs[tables[i].Name]; ok {
				tables[i].Def = &d
			}
		}
	}
	return writer.Schema{
		DB: db, CreateDatabase: createDB, Tables: tables, Views: views, ViewDeps: deps, Triggers: triggers, Routines: routines, Events: events, Defs: defs, FoldCase: foldCase,
		Latin1Columns: opt.latin1Rewrite[db],
		Warn:          func(w writer.Warning) { logWarning(opt.Log, db, w) },
	}, nil
}

// logWarning logs w for db. The table attribute is left out for a warning that
// concerns no one table.
func logWarning(log *slog.Logger, db string, w writer.Warning) {
	level := slog.LevelWarn
	if w.Info {
		level = slog.LevelInfo
	}
	if w.Table == "" {
		log.Log(context.Background(), level, w.Message, "database", db)
		return
	}
	log.Log(context.Background(), level, w.Message, "database", db, "table", w.Table)
}

// planFiles decides the output file names of db and claims them in seen, so a
// name that is already taken is an error before anything is written. A table
// that is split is claimed again under its part names later (see writeTables).
func planFiles(opt Options, db string, schema writer.Schema, seen map[string]string) (*naming.Plan, error) {
	suffix := singleFileSuffix(opt.Writer)
	var tableNames []string
	if suffix == "" {
		tableNames = make([]string, len(schema.Tables))
		for i, t := range schema.Tables {
			tableNames[i] = t.Name
		}
	}
	plan := naming.NewPlanWith(db, tableNames, naming.PlanOptions{CaseSafe: opt.CaseSafeNames, Gzip: opt.Gzip, JSONL: isJSONL(opt.Writer)})
	if plan.DBShortened() {
		opt.Log.Warn("the database part of the output file names is over the length limit and is shortened",
			"database", db, "original", plan.EscapedDB(), "shortened", plan.DBComponent())
	}
	if suffix != "" {
		if err := claim(seen, plan.SingleFile(suffix), fmt.Sprintf("the dump of database %q", db)); err != nil {
			return nil, err
		}
	} else if err := claim(seen, plan.SchemaFile(), fmt.Sprintf("the schema of database %q", db)); err != nil {
		return nil, err
	}
	for _, e := range extraFiles(opt.Writer, schema, plan) {
		if err := claim(seen, e.name, fmt.Sprintf("the %s of database %q", e.what, db)); err != nil {
			return nil, err
		}
	}
	if suffix == "" {
		for _, t := range schema.Tables {
			// This is the name of a single file; a table that is split is claimed
			// again under its part names (a provisional claim is safe: R-130).
			if err := claim(seen, plan.DataFile(t.Name), fmt.Sprintf("table %q of database %q", t.Name, db)); err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

// extraFile is a file of a database besides its schema and data files.
type extraFile struct {
	name  string                // the file name, without the directory
	what  string                // what it holds, for the message of a name clash
	write func(io.Writer) error // nil for the constraints file (see writeConstraints)
}

// extraFiles lists the routines, views, triggers, events and constraints files
// db gets, in the order they are claimed and staged. A database without
// routines, views, triggers or events has no such file, so the file of an
// earlier dump does not outlive them (see removeStale). The lists are nil for a writer that cannot
// write them (see readSchema). The constraints file is always there for a
// writer that has one, empty or not. It is a pure function of its inputs, so
// planFiles (claim) and writeExtraFiles (stage) see the same list.
func extraFiles(wr writer.Writer, schema writer.Schema, plan *naming.Plan) []extraFile {
	var files []extraFile
	if rw, ok := wr.(writer.RoutineWriter); ok && len(schema.Routines) > 0 {
		files = append(files, extraFile{plan.RoutinesFile(), "routines", func(w io.Writer) error { return rw.WriteRoutines(w, schema) }})
	}
	if vw, ok := wr.(writer.ViewWriter); ok && len(schema.Views) > 0 {
		files = append(files, extraFile{plan.ViewsFile(), "views", func(w io.Writer) error { return vw.WriteViews(w, schema) }})
	}
	if tw, ok := wr.(writer.TriggerWriter); ok && len(schema.Triggers) > 0 {
		files = append(files, extraFile{plan.TriggersFile(), "triggers", func(w io.Writer) error { return tw.WriteTriggers(w, schema) }})
	}
	if ew, ok := wr.(writer.EventWriter); ok && len(schema.Events) > 0 {
		files = append(files, extraFile{plan.EventsFile(), "events", func(w io.Writer) error { return ew.WriteEvents(w, schema) }})
	}
	if _, ok := wr.(writer.ConstraintWriter); ok {
		// Staged by writeConstraints once every database is read, not here.
		files = append(files, extraFile{plan.ConstraintsFile(), "constraints", nil})
	}
	return files
}

// writeTables stages the data file(s) of every table and sets tot to their
// totals. The tables are read and written in parallel, one per reader, the
// largest estimate first (readOrder). Whatever order they start or finish in,
// the output is the same: file contents depend on the table alone, and the
// checks below run in table order. For a single-file writer it returns the
// temporary data file of each table, in table-name order; the caller folds them
// into the one output file.
func writeTables[R rowSource](ctx context.Context, opt Options, readers []R, db string, tables []source.TableInfo, plan *naming.Plan, seen map[string]string, st *stage, tot *dbTotals) ([]string, error) {
	single := singleFileSuffix(opt.Writer) != ""
	results := make([]tableResult, len(tables))
	errs := eachTable(ctx, readers, readOrder(tables, len(readers)), func(ctx context.Context, r R, i int) error {
		var err error
		results[i], err = writeTable(ctx, opt, r, plan, db, tables[i], st)
		return err
	})
	if err := firstError(ctx, errs); err != nil {
		return nil, err
	}
	// A cancel before the first table started leaves no error behind.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	*tot = dbTotals{tables: len(tables)}
	var parts []string
	for i, t := range tables {
		tot.rows += results[i].rows
		tot.bytes += results[i].bytes
		if single {
			parts = append(parts, results[i].partTmp)
			continue
		}
		names := results[i].names
		tot.files += len(names)
		if len(names) <= 1 {
			continue
		}
		// Claim the part names like the others, before anything is committed.
		for _, n := range names {
			if err := claim(seen, n, fmt.Sprintf("table %q of database %q", t.Name, db)); err != nil {
				return nil, err
			}
		}
	}
	if single {
		// One file per database holds every table.
		tot.files = 1
	}
	// Nothing below can fail inside writeTables. The tables finish in any order,
	// so the warnings of the writer are logged here, in table order, and only for
	// a database that got this far (a failed table or a name clash is reported by
	// its error alone, R-280). A later step (another database, the commit) can
	// still fail the run, as it could for the warnings logged before (R-055).
	for i, t := range tables {
		for _, w := range results[i].warnings {
			logWarning(opt.Log, db, w)
		}
		if single {
			continue
		}
		// The final names are known only now; say what is shortened for the
		// files that are written (a part number can shorten the table part
		// further than it is for a single file).
		if n := len(results[i].names); plan.TableShortened(t.Name, n) {
			warnTableShortened(opt.Log, db, t.Name, plan.EscapedTable(t.Name), plan.TableComponent(t.Name, n))
		}
	}
	return parts, nil
}

// writeExtraFiles stages the files of extraFiles.
func writeExtraFiles(opt Options, schema writer.Schema, plan *naming.Plan, st *stage) error {
	for _, e := range extraFiles(opt.Writer, schema, plan) {
		if e.write == nil {
			continue
		}
		if err := st.create(filepath.Join(opt.OutDir, e.name), e.write); err != nil {
			return err
		}
	}
	return nil
}

// writeConstraints stages the constraints file of every database, once all of
// them are read: a foreign key between two databases is in the file of the one
// that runs later, so a file needs the definitions of the others. Only what
// they check is kept (tables and definitions, no rows).
func writeConstraints(opt Options, cw writer.ConstraintWriter, schemas map[string]writer.Schema, plans map[string]*naming.Plan, st *stage) error {
	all := make([]writer.Schema, 0, len(opt.DBs))
	for _, db := range opt.DBs {
		s := schemas[db]
		s.ConstraintsFile = plans[db].ConstraintsFile()
		all = append(all, s)
	}
	for i, db := range opt.DBs {
		s := all[i]
		s.Peers = slices.Concat(all[:i], all[i+1:])
		if err := st.create(filepath.Join(opt.OutDir, s.ConstraintsFile), func(w io.Writer) error { return cw.WriteConstraints(w, s) }); err != nil {
			return fmt.Errorf("database %q: %w", db, err)
		}
	}
	return nil
}

// rowSource is what writeTable reads rows from: a *source.Snapshot, or a fake
// in tests.
type rowSource interface {
	EachRow(ctx context.Context, t source.TableInfo, fn func(row []sqlvalue.Value) error) error
}

// tableResult is what writeTable wrote for a table: the final names of its data
// files (without the directory), the rows, the bytes of the files, and what the
// writer could not carry over (logged by writeTables, in table order).
type tableResult struct {
	names    []string
	partTmp  string // temp path of the data of a single-file writer
	rows     int64
	bytes    int64
	warnings []writer.Warning
}

// countingFile counts the bytes written to a staged data file into *n. Only
// Write and Close are passed on: the writers take an io.WriteCloser and use
// nothing else (R-177). When total is not nil, the same bytes are added to it
// (the bytes of the run's progress).
type countingFile struct {
	io.WriteCloser
	n     *int64
	total *atomic.Int64
}

func (c countingFile) Write(p []byte) (int, error) {
	n, err := c.WriteCloser.Write(p)
	*c.n += int64(n)
	if c.total != nil {
		c.total.Add(int64(n))
	}
	return n, err
}

// writeTable streams the rows of t from r into the writer, stages the data
// files, and logs the table as dumped (Info: rows, bytes, files, duration; never
// a value). No row is held: each one is written as it is read. The number of
// files is known only at the end, and the names depend on it, so the files are
// renamed to their final names then.
func writeTable(ctx context.Context, opt Options, r rowSource, plan *naming.Plan, db string, t source.TableInfo, st *stage) (tableResult, error) {
	start := time.Now()
	// Before the writer sees the table and before the first row is read.
	var err error
	t.Columns = markLatin1(opt.latin1, db, t.Name, t.Columns)
	t.Latin1Flag = opt.latin1Flag
	if t.Mask, err = opt.maskPlan.Table(db, t.Name, t.Columns); err != nil {
		return tableResult{}, fmt.Errorf("table %q: %w", t.Name, err)
	}
	if t.Unique, err = opt.maskPlan.Uniques(db, t.Name, t.Columns); err != nil {
		return tableResult{}, fmt.Errorf("table %q: %w", t.Name, err)
	}
	// A mask on the ordering key changes the order: the reader sorts the masked rows
	// by the new key (B-171).
	if t.Reorder, err = opt.maskPlan.Reorder(db, t.Name, t.Columns); err != nil {
		return tableResult{}, fmt.Errorf("table %q: %w", t.Name, err)
	}
	// Hooks and error messages see this path for every file of the table.
	provisional := filepath.Join(opt.OutDir, plan.DataFile(t.Name))
	singleSuffix := singleFileSuffix(opt.Writer)
	single := singleSuffix != ""
	singlePath := filepath.Join(opt.OutDir, plan.SingleFile(singleSuffix))
	var staged []int
	var partTmps []string
	var res tableResult
	open := func() (io.WriteCloser, error) {
		if single {
			// The part is never compressed and is not an output file: the commit
			// folds it into the one file of the database (writeSingleFile).
			tf, err := st.openRaw(singlePath)
			if err != nil {
				return nil, err
			}
			partTmps = append(partTmps, tf.tmp)
			return countingFile{tf, &res.bytes, opt.prog.bytesCounter()}, nil
		}
		tf, err := st.open(provisional)
		if err != nil {
			return nil, err
		}
		staged = append(staged, tf.idx)
		return countingFile{tf, &res.bytes, opt.prog.bytesCounter()}, nil
	}
	rw, err := opt.Writer.NewRowWriter(db, t, open)
	if err != nil {
		return tableResult{}, err
	}
	opt.prog.begin(db, t.Name)
	finished := false
	defer func() { opt.prog.end(db, t.Name, finished) }()
	// A failure of the writer is reported as it is; a failure of the read is
	// worded with the table.
	var writeErr error
	var readErr error
	// A table without data is not read: the writer is closed without a row, which
	// gives the file of an empty table.
	if !t.NoData {
		readErr = r.EachRow(ctx, t, func(row []sqlvalue.Value) error {
			if writeErr = rw.Write(row); writeErr == nil {
				res.rows++
				opt.prog.addRow()
			}
			return writeErr
		})
	}
	closeErr := rw.Close()
	switch {
	case writeErr != nil:
		return tableResult{}, writeErr
	case readErr != nil:
		return tableResult{}, fmt.Errorf("table %q: %w", t.Name, readErr)
	case closeErr != nil:
		return tableResult{}, closeErr
	}
	if single {
		if len(partTmps) != 1 {
			return tableResult{}, fmt.Errorf("table %q: the writer produced %d data files for a single-file target", t.Name, len(partTmps))
		}
		res.partTmp = partTmps[0]
	} else {
		names, err := dataFileNames(plan, t.Name, len(staged))
		if err != nil {
			return tableResult{}, err
		}
		for i, idx := range staged {
			st.setFinal(idx, filepath.Join(opt.OutDir, names[i]))
		}
		res.names = names
	}
	finished = true
	// After the last failure point, so a table that is not output is not reported.
	// They are logged by writeTables, in table order, once every table of the database is written.
	if w, ok := rw.(writer.Warner); ok {
		res.warnings = w.Warnings()
	}
	// Progress, not a result: the files are staged and the run can still fail
	// before the commit (R-174).
	files := len(res.names)
	if single {
		files = 1
	}
	attrs := []any{"database", db, "table", t.Name,
		"rows", res.rows, "bytes", res.bytes, "files", files, "duration", time.Since(start)}
	if t.NoData {
		// Only a table that was not read says so; the line of the others is as it was.
		attrs = append(attrs, "data", "skipped")
	}
	opt.Log.Info("table dumped", attrs...)
	if t.Where != "" {
		// The condition is the user's text and stays out of the log.
		opt.Log.Info("table rows limited by --where", "database", db, "table", t.Name, "rows", res.rows)
	}
	return res, nil
}

// dataFileNames returns the final names of the n data files of a table. A
// writer that wrote none would leave the table without a file and no error, so
// that is refused.
func dataFileNames(plan *naming.Plan, table string, n int) ([]string, error) {
	if n == 0 {
		return nil, fmt.Errorf("table %q: the writer produced no data file", table)
	}
	return plan.DataFileParts(table, n), nil
}

// readOrder returns the indexes of tables in the order the readers start them:
// the largest TableInfo.ApproxRows first, equal estimates by name. A big table
// that starts last would leave one reader working alone at the end. Only the
// start order changes; the files and the checks stay in table order. With one
// reader the order is the table order, as it was before.
func readOrder(tables []source.TableInfo, readers int) []int {
	order := make([]int, len(tables))
	for i := range order {
		order[i] = i
	}
	if readers > 1 {
		slices.SortStableFunc(order, func(a, b int) int {
			return cmp.Or(cmp.Compare(readCost(tables[b]), readCost(tables[a])), cmp.Compare(tables[a].Name, tables[b].Name))
		})
	}
	return order
}

// readCost is the estimate readOrder sorts by: a table whose rows are not
// dumped is never read, so it counts as empty.
func readCost(t source.TableInfo) int64 {
	if t.NoData {
		return 0
	}
	return t.ApproxRows
}

// eachTable calls fn(ctx, reader, i) for every i in order, on len(readers)
// goroutines at a time, each with a reader of its own, and returns the error
// of every call, indexed by i (nil for the calls that succeeded or never ran;
// order is a permutation of [0, len(order))). After the first failure no new
// call starts and ctx is canceled for the running ones. It returns when all
// goroutines are done, so the readers are free again.
func eachTable[R any](ctx context.Context, readers []R, order []int, fn func(ctx context.Context, r R, i int) error) []error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	n := len(order)
	// A repeated or out-of-range index would dump one table twice and skip
	// another with no error; that is a bug of the caller, not a runtime case.
	seen := make([]bool, n)
	for _, i := range order {
		if i < 0 || i >= n || seen[i] {
			panic(fmt.Sprintf("eachTable: order %v is not a permutation of [0, %d)", order, n))
		}
		seen[i] = true
	}
	errs := make([]error, n)
	var next atomic.Int64
	var wg sync.WaitGroup
	for _, r := range readers {
		wg.Go(func() {
			for ctx.Err() == nil {
				k := int(next.Add(1)) - 1
				if k >= n {
					return
				}
				i := order[k]
				if errs[i] = fn(ctx, r, i); errs[i] != nil {
					cancel()
				}
			}
		})
	}
	wg.Wait()
	return errs
}

// firstError returns the error of the first table (in table order) that
// failed for a reason of its own. A table that failed only because eachTable
// canceled it after another one had failed is not the cause, so it is skipped
// unless ctx itself was canceled. With several real failures the one reported
// can still depend on timing (the first failure cancels the tables still
// running); serially it is always the first table in order. With --jobs above 1
// the start order also follows the row estimates (readOrder), which is one more
// thing that decides it; the output of a run that succeeds does not depend on it.
func firstError(ctx context.Context, errs []error) error {
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil || !errors.Is(err, context.Canceled) {
			return err
		}
	}
	return first
}

// claim checks the length of an output file name and records it in seen,
// failing if another output file has the same name ignoring case. It stops at
// the first problem claimFindings reports.
func claim(seen map[string]string, name, what string) error {
	return finding.FirstError(claimFindings(seen, name, what))
}

// claimFindings is the check C15 for one output file name: every problem with
// the name (its length, a collision with a file in seen ignoring case), in that
// order. The name is recorded in seen unless it collides.
func claimFindings(seen map[string]string, name, what string) []finding.Finding {
	var out []finding.Finding
	if len(name) > naming.MaxFileNameBytes {
		out = append(out, finding.Finding{ID: "C15", Severity: finding.Error, Scope: finding.Table, Object: name,
			Message: fmt.Sprintf("output file name for %s is %d bytes, over the %d-byte limit: %s",
				what, len(name), naming.MaxFileNameBytes, name)})
	}
	// check decides C10 with the same function.
	if err := naming.Claim(seen, name, what); err != nil {
		out = append(out, finding.Finding{ID: "C15", Severity: finding.Error, Scope: finding.Table, Object: name,
			Message: err.Error()})
	}
	return out
}

// warnTableShortened says that the table part of the data file names of a table
// is shortened. Names that are shortened because they would collide are
// reported by claim.
func warnTableShortened(log *slog.Logger, db, table, original, shortened string) {
	log.Warn("the table part of the output file names is over the length limit and is shortened",
		"database", db, "table", table, "original", original, "shortened", shortened)
}

// ownedEntries returns the names of the entries in dir that belong to the dump
// of the database of plan. An entry with an owned name that is not a regular
// file (a symlink, a directory, ...) is an error.
func ownedEntries(dir string, plan *naming.Plan) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var owned []string
	for _, e := range entries {
		if !plan.IsOwned(e.Name()) {
			continue
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("refusing to replace %s: not a regular file", filepath.Join(dir, e.Name()))
		}
		owned = append(owned, e.Name())
	}
	return owned, nil
}

// removeStale deletes the files of the earlier dump of the database of plan
// that this run did not write again.
func removeStale(log *slog.Logger, dir, db string, plan *naming.Plan, written map[string]bool) error {
	owned, err := ownedEntries(dir, plan)
	if err != nil {
		return err
	}
	for _, name := range owned {
		if written[name] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
		log.Info("removed a file of an earlier dump", "database", db, "file", name)
	}
	return nil
}

// Temporary files live in the output directory, so that renaming them into
// place never crosses a file system. The names are short (a final name can
// already be 255 bytes), not *.sql (so docker-entrypoint-initdb.d skips them)
// and recognizable, so a run killed before it could clean up is swept by the
// next one.
const (
	tmpPrefix = ".mysqldance-"
	tmpSuffix = ".tmp"
)

// isTempName reports whether name is one of the temporary names of a run:
// those of staged files and of the sort's scratch files.
func isTempName(name string) bool {
	return strings.HasPrefix(name, tmpPrefix) && strings.HasSuffix(name, tmpSuffix)
}

// sweepTemps removes the temporary files an earlier run left behind.
func sweepTemps(log *slog.Logger, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && isTempName(n) {
			if err := os.Remove(filepath.Join(dir, n)); err != nil {
				return err
			}
			log.Debug("removed a temporary file of an earlier run", "file", n)
		}
	}
	return nil
}

// stage collects the output of a run under temporary names. Nothing at a
// final path changes until commit, so a run that fails earlier leaves the
// previous dump as it was.
type stage struct {
	dir  string
	mode os.FileMode // 0 = 0666 filtered by the umask
	gzip bool        // Options.Gzip; the scratch files of the sort are never compressed
	// noSync skips the sync of each staged file: the files of an archive are
	// never renamed into place, only copied into the tar, which is synced.
	noSync bool
	// wrap is Options.FileWriter.
	wrap func(path string, f *os.File) io.Writer
	// mu guards n, files, rawTemps and scratch: create is called by several
	// goroutines (one per reader). n numbers the temporary names.
	mu    sync.Mutex
	n     int
	files []stagedFile
	// rawTemps holds the temporary files of the table parts of a single-file
	// dump. They are never output files: writeSingleFile folds them into the one
	// file and removes them, and discard removes what is left after a failure.
	rawTemps map[string]bool
	// scratch holds the scratch files of the sort that are not removed yet. They
	// are never renamed into place: discard removes what is left.
	scratch map[string]*scratchFile
}

type stagedFile struct {
	tmp, final string
	renamed    bool
}

// create writes a new temporary file with write, destined for the final path.
// The temporary file must not exist (O_EXCL never follows a symlink).
// Permissions follow the umask unless s.mode is set, which is applied exactly.
func (s *stage) create(final string, write func(io.Writer) error) error {
	tf, err := s.open(final)
	if err != nil {
		return err
	}
	err = write(tf.w)
	if err != nil {
		err = fmt.Errorf("write %s: %w", tf.label, err)
	}
	return tf.finish(err)
}

// tempFile is a staged file whose contents are written incrementally. Its
// final path may be set after the contents are written (see setFinal).
type tempFile struct {
	idx   int // index in the stage's files; -1 for a raw temp
	tmp   string
	f     *os.File
	w     io.Writer
	gz    *gzip.Writer  // w when the file is compressed, else nil
	buf   *bufio.Writer // takes the compressed bytes of gz; nil without gz
	label string        // the path in error messages
	sync  bool          // sync before closing
}

// open creates a new temporary file and records it before anything is written,
// so a partial file is removed by discard. final is the path the file is
// renamed to unless setFinal says otherwise; Options.FileWriter and error
// messages see it as the file's path.
func (s *stage) open(final string) (*tempFile, error) {
	idx := 0
	f, err := s.openTemp("", os.O_WRONLY, func(tmp string) {
		s.files = append(s.files, stagedFile{tmp: tmp, final: final})
		idx = len(s.files) - 1
	})
	if err != nil {
		return nil, err
	}
	var w io.Writer = f
	if s.wrap != nil {
		w = s.wrap(final, f)
	}
	tf := &tempFile{idx: idx, tmp: f.Name(), f: f, w: w, label: final, sync: !s.noSync}
	if s.gzip {
		// The compressor hands out a few hundred bytes at a time.
		tf.buf = bufio.NewWriter(w)
		if tf.gz, err = newGzipWriter(tf.buf); err != nil {
			return nil, errors.Join(err, f.Close())
		}
		tf.w = tf.gz
	}
	return tf, nil
}

// openRaw opens a temporary file that is never compressed, never wrapped by
// Options.FileWriter and never renamed into place: a part of a single-file dump
// that writeSingleFile folds into the output file. label is the path in error
// messages. discard removes it unless removeRaw removes it first.
func (s *stage) openRaw(label string) (*tempFile, error) {
	f, err := s.openTemp("", os.O_WRONLY, func(tmp string) {
		if s.rawTemps == nil {
			s.rawTemps = map[string]bool{}
		}
		s.rawTemps[tmp] = true
	})
	if err != nil {
		return nil, err
	}
	return &tempFile{idx: -1, tmp: f.Name(), f: f, w: f, label: label, sync: false}, nil
}

// removeRaw deletes a raw temporary file after it was folded into the output
// file, so discard does not remove it again. A file that is already gone is
// not an error.
func (s *stage) removeRaw(tmp string) error {
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.mu.Lock()
	delete(s.rawTemps, tmp)
	s.mu.Unlock()
	return nil
}

// gzipLevel is the compression level of --compress gzip. It is part of the
// output: changing it changes the bytes of every file (the README states it).
const gzipLevel = 6

// newGzipWriter returns the compressor of one output file. The header carries no
// name and no modification time, and says the system is unknown, so the same
// contents give the same bytes (design 19.3) with the same version of Go.
func newGzipWriter(w io.Writer) (*gzip.Writer, error) {
	zw, err := gzip.NewWriterLevel(w, gzipLevel)
	if err != nil {
		return nil, err
	}
	zw.OS = 255
	return zw, nil
}

// openTemp creates a new temporary file in the stage's directory, named
// .mysqldance-<infix>NNNN.tmp, with the mode of the output files (the umask
// filters the mode given to OpenFile, so an exact mode is set afterwards).
// record is called, with the lock held, once the file exists and before anything
// is written, so that a partial file is removed by discard. The number in the
// name only has to be unique: staged files are renamed to their final names.
func (s *stage) openTemp(infix string, flag int, record func(tmp string)) (*os.File, error) {
	s.mu.Lock()
	s.n++
	tmp := filepath.Join(s.dir, fmt.Sprintf("%s%s%04d%s", tmpPrefix, infix, s.n, tmpSuffix))
	s.mu.Unlock()
	f, err := os.OpenFile(tmp, flag|os.O_CREATE|os.O_EXCL, cmp.Or(s.mode, 0o666))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	record(tmp)
	s.mu.Unlock()
	if s.mode != 0 {
		if err := f.Chmod(s.mode); err != nil {
			return nil, errors.Join(fmt.Errorf("chmod %s: %w", tmp, err), f.Close())
		}
	}
	return f, nil
}

// scratchFile is a scratch file of the external sort, in the output directory.
type scratchFile struct {
	*os.File
	s *stage
}

// newScratch creates a scratch file for the sort of a table without a key. It
// has the mode of the output files, so it is never more open than the data it
// holds will be once written out. extsort removes it as soon as its run is
// merged; a failed or interrupted run removes what is left in discard.
func (s *stage) newScratch() (extsort.File, error) {
	var name string
	f, err := s.openTemp("sort-", os.O_RDWR, func(tmp string) {
		if s.scratch == nil {
			s.scratch = map[string]*scratchFile{}
		}
		s.scratch[tmp] = nil // set below; nil if the chmod fails, so discard still unlinks it
		name = tmp
	})
	if err != nil {
		return nil, err
	}
	sf := &scratchFile{f, s}
	s.mu.Lock()
	s.scratch[name] = sf
	s.mu.Unlock()
	return sf, nil
}

// Remove closes and deletes the file. It may be called again.
func (f *scratchFile) Remove() error {
	f.s.mu.Lock()
	_, live := f.s.scratch[f.Name()]
	delete(f.s.scratch, f.Name())
	f.s.mu.Unlock()
	if !live {
		return nil
	}
	err := f.Close()
	if rerr := os.Remove(f.Name()); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		err = errors.Join(err, rerr)
	}
	return err
}

// setFinal changes the path the file is renamed to.
func (s *stage) setFinal(idx int, final string) {
	s.mu.Lock()
	s.files[idx].final = final
	s.mu.Unlock()
}

func (t *tempFile) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if err != nil {
		err = fmt.Errorf("write %s: %w", t.label, err)
	}
	return n, err
}

// Close finishes the file as finish does after writes that all succeeded.
func (t *tempFile) Close() error { return t.finish(nil) }

// finish ends the gzip stream if there is one, syncs the file if it is one that
// is renamed into place (t.sync), and closes it. werr is the error of writing
// it.
func (t *tempFile) finish(werr error) error {
	err := werr // already worded by the caller
	// The compressor holds data until Close writes the rest of the stream, so a
	// failure here leaves a cut file, which must not be committed.
	if err == nil && t.gz != nil {
		if err = t.gz.Close(); err == nil {
			err = t.buf.Flush()
		}
		if err != nil {
			err = fmt.Errorf("write %s: %w", t.label, err)
		}
	}
	// Sync before the rename can become durable, or a crash could leave an
	// empty file in place of the previous dump.
	if err == nil && t.sync {
		if err = t.f.Sync(); err != nil {
			err = fmt.Errorf("write %s: %w", t.label, err)
		}
	}
	if cerr := t.f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("write %s: %w", t.label, cerr)
	}
	return err
}

// commit renames every temporary file to its final path, replacing the file
// of the previous dump atomically. The renames are the only step after which
// a failure can leave a mix of old and new files.
func (s *stage) commit() error {
	for i := range s.files {
		f := &s.files[i]
		if err := os.Rename(f.tmp, f.final); err != nil {
			return err
		}
		f.renamed = true
	}
	// Make the renames durable.
	return syncDir(s.dir)
}

// syncDir makes the renames in dir durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// discard removes the temporary files that were not renamed.
func (s *stage) discard() error {
	var errs []error
	s.mu.Lock()
	left := s.scratch
	s.scratch = nil
	raw := s.rawTemps
	s.rawTemps = nil
	s.mu.Unlock()
	for tmp := range raw {
		if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for tmp, f := range left {
		// Close the handle too: a later Remove finds nothing registered and
		// would not.
		if f != nil {
			_ = f.Close()
		}
		if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, f := range s.files {
		if f.renamed {
			continue
		}
		if err := os.Remove(f.tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
