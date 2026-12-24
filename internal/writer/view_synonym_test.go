package writer

import "testing"

// MariaDB and MySQL 5.5 and 5.6 store UPPER and LOWER as ucase and lcase, their
// synonyms, and the views are converted as if written with the former.
func TestConvertViewUcaseLcase(t *testing.T) {
	const body = "select ucase(`t`.`name`) AS `x`,lcase(`t`.`name`) AS `y` from `t` group by `t`.`name`"
	env := pgViewEnv{}
	pg, _, reason := convertPostgresView("v", viewHead+body, env)
	if wantPG := "CREATE VIEW \"v\" AS select upper(\"t\".\"name\") AS \"x\",lower(\"t\".\"name\") AS \"y\" from \"t\" group by \"t\".\"name\";\n"; pg != wantPG {
		t.Errorf("PostgreSQL: got %q, reason %q, want %q", pg, reason, wantPG)
	}
	lite, caution, reason := convertView(sqliteDialect, nil, nil, "v", viewHead+body)
	if wantLite := "CREATE VIEW `v` AS select upper(`t`.`name`) AS `x`,lower(`t`.`name`) AS `y` from `t` group by `t`.`name`;\n"; lite != wantLite {
		t.Errorf("SQLite: got %q, caution %q, reason %q, want %q", lite, caution, reason, wantLite)
	}
}
