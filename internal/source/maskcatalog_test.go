package source

import (
	"reflect"
	"testing"

	"mysqldance/internal/mask"
)

func TestCatalogTables(t *testing.T) {
	objects := []Object{
		{Name: "v", View: true},
		{Name: "skip", Excluded: true},
		{Name: "nodata", NoData: true},
		{
			Name:    "t",
			OrderBy: []string{"id"},
			Def: TableDef{
				Columns: []ColumnDef{
					{Name: "id", Type: "int unsigned", DataType: "int"},
					{Name: "s", Type: "varchar(5)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_0900_ai_ci", Nullable: true},
					{Name: "g", Type: "int", DataType: "int", Generated: true, GenExpr: "(`id` + 1)"},
				},
				Indexes: []IndexDef{{Name: "uq", Unique: true, Parts: []IndexPart{{Column: "s", Prefix: true}, {Column: "", Expression: "lower(`s`)"}}}},
				ForeignKeys: []ForeignKey{{
					Name: "fk", Columns: []string{"id"}, RefSchema: "o", RefTable: "p", RefColumns: []string{"pid"},
				}},
				Checks: []CheckDef{{Name: "ck", Clause: "(`s` <> '')", Enforced: true}, {Name: "ck2", Clause: "(`id` > 0)"}},
				Partitions: []PartitionDef{
					{Method: "RANGE COLUMNS", Expression: "`id`"},
					{Method: "HASH", Expression: "length(`s`)", Sub: true},
				},
			},
		},
	}
	got := CatalogTables(objects)
	if !got[0].View || !got[1].Excluded || !got[2].NoData {
		t.Errorf("view, excluded and no-data flags lost: %+v", got[:3])
	}
	want := mask.CatalogTable{
		Name:    "t",
		OrderBy: []string{"id"},
		Columns: []mask.CatalogColumn{
			{Name: "id", TypeName: "UNSIGNED INT", ColumnType: "int unsigned", DataType: "int"},
			{Name: "s", TypeName: "VARCHAR", ColumnType: "varchar(5)", DataType: "varchar", CharacterSet: "utf8mb4", Collation: "utf8mb4_0900_ai_ci", Nullable: true},
			{Name: "g", TypeName: "INT", ColumnType: "int", DataType: "int", Generated: true, GenExpr: "(`id` + 1)"},
		},
		// The functional key part has no column and is left out, but the index is
		// marked; so is the column of which only a prefix is indexed.
		Indexes:     []mask.CatalogIndex{{Name: "uq", Unique: true, Columns: []string{"s"}, PrefixColumns: []string{"s"}, Functional: true, Expressions: []string{"lower(`s`)"}}},
		ForeignKeys: []mask.CatalogFK{{Name: "fk", Columns: []string{"id"}, RefDB: "o", RefTable: "p", RefColumns: []string{"pid"}}},
		Checks:      []mask.CatalogCheck{{Name: "ck", Clause: "(`s` <> '')"}, {Name: "ck2", Clause: "(`id` > 0)", NotEnforced: true}},
		Partitions: []mask.CatalogPartition{
			{Method: "RANGE COLUMNS", Expression: "`id`"},
			{Method: "HASH", Expression: "length(`s`)", Sub: true},
		},
	}
	if !reflect.DeepEqual(got[3], want) {
		t.Errorf("got  %+v\nwant %+v", got[3], want)
	}
}
