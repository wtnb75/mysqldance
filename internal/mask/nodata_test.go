package mask

import (
	"strings"
	"testing"
)

// noDataCatalog is strictCatalog with the table audit dumped without data
// (--no-data-table): its schema is output, its rows are not.
func noDataCatalog() Catalog {
	cat := strictCatalog()
	cat.Databases["shop"][3] = CatalogTable{Name: "audit", NoData: true}
	return cat
}

// A rule on a table whose rows are not output would do nothing, so it is
// rejected like one on an excluded table.
func TestRuleOnNoDataTableIsRejected(t *testing.T) {
	for _, key := range []string{"shop.audit.msg", "shop.audit.*"} {
		_, err := resolveStrict(t, noDataCatalog(), "version: 1\nrules:\n  "+key+":\n    use: keep\n")
		if err == nil {
			t.Errorf("%s: a rule on a table without data passed", key)
			continue
		}
		if !strings.Contains(err.Error(), "audit") || !strings.Contains(err.Error(), "--no-data-table") {
			t.Errorf("%s: err = %v, want it to name the table and --no-data-table", key, err)
		}
	}
}

// The columns of a table without data are not output, so --strict-columns does
// not ask for a decision on them.
func TestStrictColumnsSkipsNoDataTable(t *testing.T) {
	cat := noDataCatalog()
	cat.Databases["shop"][3].Columns = []CatalogColumn{{Name: "msg", TypeName: "TEXT"}}
	rules := strictParse(t, "version: 1\nrules:\n  shop.users.*:\n    use: keep\n  shop.orders.*:\n    use: keep\n  blog.posts.*:\n    use: keep\n")
	if err := rules.CheckStrictColumns(cat); err != nil {
		t.Errorf("CheckStrictColumns: %v", err)
	}
}
