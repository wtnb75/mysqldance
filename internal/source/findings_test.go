package source

import (
	"strings"
	"testing"

	"mysqldance/internal/finding"
)

func TestTableTypeFindingsReturnsAll(t *testing.T) {
	fs := tableTypeFindings([]tableRow{
		{name: "a", typ: "BASE TABLE"},
		{name: "s", typ: "SEQUENCE"},
		{name: "v", typ: "VIEW"},
		{name: "h", typ: "SYSTEM VERSIONED"},
	})
	if len(fs) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(fs), fs)
	}
	for i, want := range []struct{ object, typ string }{{"s", "SEQUENCE"}, {"h", "SYSTEM VERSIONED"}} {
		f := fs[i]
		if f.ID != "C07" || f.Severity != finding.Error || f.Scope != finding.Table || f.Object != want.object {
			t.Errorf("finding %d = %+v, want C07 error on table %q", i, f, want.object)
		}
		if !strings.Contains(f.Message, want.typ) {
			t.Errorf("finding %d message %q lacks the type %q", i, f.Message, want.typ)
		}
	}
}

func TestColumnVisibilityFindingsReturnsAll(t *testing.T) {
	create := "CREATE TABLE `t` (\n  `id` int NOT NULL,\n  `a` int,\n  `b` int\n)"
	fs, err := columnVisibilityFindings("t", create, []columnRow{{name: "id"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("got %d findings, want 1: %+v", len(fs), fs)
	}
	f := fs[0]
	if f.ID != "C05" || f.Severity != finding.Error || f.Scope != finding.Table || f.Object != "t" {
		t.Errorf("finding = %+v, want C05 error on table t", f)
	}
	if !strings.Contains(f.Message, "`a`") || !strings.Contains(f.Message, "`b`") {
		t.Errorf("message %q must name both hidden columns", f.Message)
	}
}

func TestColumnVisibilityFindingsCountMismatch(t *testing.T) {
	create := "CREATE TABLE `t` (\n  `id` int NOT NULL\n)"
	fs, err := columnVisibilityFindings("t", create, []columnRow{{name: "id"}, {name: "extra"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || !strings.Contains(fs[0].Message, "defines 1 columns but information_schema lists 2") {
		t.Errorf("findings = %+v, want the count mismatch", fs)
	}
}

func TestColumnVisibilityFindingsClean(t *testing.T) {
	create := "CREATE TABLE `t` (\n  `id` int NOT NULL\n)"
	fs, err := columnVisibilityFindings("t", create, []columnRow{{name: "id"}})
	if err != nil || len(fs) != 0 {
		t.Errorf("got %+v, %v; want no findings", fs, err)
	}
}

func TestNonInnoDBFindingsReturnsAll(t *testing.T) {
	fs := nonInnoDBFindings([]engineRow{
		{schema: "d1", table: "m", engine: "MyISAM"},
		{schema: "d1", table: "i", engine: "InnoDB"},
		{schema: "d2", table: "a", engine: "ARCHIVE"},
	})
	if len(fs) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(fs), fs)
	}
	if fs[0].ID != "C06" || fs[0].Message != "table `d1`.`m` (MyISAM)" {
		t.Errorf("finding 0 = %+v", fs[0])
	}
	if fs[1].Message != "table `d2`.`a` (ARCHIVE)" {
		t.Errorf("finding 1 = %+v", fs[1])
	}
}

func TestLockFindingsNotForTiDB(t *testing.T) {
	engines := []engineRow{{schema: "d1", table: "m", engine: "MyISAM"}}
	if fs := lockFindings(dialect{noGlobalLock: true}, false, engines); len(fs) != 0 {
		t.Errorf("no-global-lock dialect: got %+v, want none", fs)
	}
	fs := lockFindings(dialect{}, false, engines)
	if len(fs) != 1 || fs[0].ID != "C06" {
		t.Errorf("got %+v, want one C06", fs)
	}
}

func TestViewDefinitionFindingsReturnsAll(t *testing.T) {
	fs := viewDefinitionFindings(map[string]string{
		"ok":  "select 1",
		"v2":  "",
		"v1":  "",
		"ok2": "select 2",
	})
	if len(fs) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(fs), fs)
	}
	for i, name := range []string{"v1", "v2"} {
		f := fs[i]
		if f.ID != "C04" || f.Severity != finding.Error || f.Scope != finding.Table || f.Object != name {
			t.Errorf("finding %d = %+v, want C04 error on view %q (sorted by name)", i, f, name)
		}
	}
	if want := "the definition of view `v1` is not visible (SHOW VIEW privilege)"; fs[0].Message != want {
		t.Errorf("message = %q, want %q", fs[0].Message, want)
	}
}

func TestQualifyPutsTheDatabaseInFrontOfEveryObject(t *testing.T) {
	s := &Snapshot{name: "d1"}
	fs := s.qualify([]finding.Finding{{ID: "C04", Object: "v1"}, {ID: "C07", Object: "s"}})
	if fs[0].Object != "d1.v1" || fs[1].Object != "d1.s" {
		t.Errorf("objects = %q, %q", fs[0].Object, fs[1].Object)
	}
}

// TestViewsByDefinitionFollowsViewDeps: check C04 reads VIEW_DEFINITION on
// exactly the servers where the dump reads the references from it.
func TestViewsByDefinitionFollowsViewDeps(t *testing.T) {
	for _, v := range []string{"8.0.36", "8.4.0", "5.7.44", "5.6.51", "5.5.62", "10.11.6-MariaDB", "8.0.11-TiDB-v8.5.7"} {
		d, err := dialectFor(v)
		if err != nil {
			t.Fatal(err)
		}
		wantDefs := d.name != "mysql8"
		if d.viewsByDefinition != wantDefs {
			t.Errorf("dialectFor(%q).viewsByDefinition = %v, want %v", v, d.viewsByDefinition, wantDefs)
		}
	}
}
