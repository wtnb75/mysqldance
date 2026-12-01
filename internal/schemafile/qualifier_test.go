package schemafile

import "testing"

func TestMentionsDB(t *testing.T) {
	tests := []struct {
		name string
		stmt string
		db   string
		fold bool
		want bool
	}{
		{"bare table", "INSERT INTO app.log VALUES (1)", "app", false, true},
		{"quoted db and table", "INSERT INTO `app`.`log` VALUES (1)", "app", false, true},
		{"quoted db bare table", "INSERT INTO `app`.log VALUES (1)", "app", false, true},
		{"function call", "SET x = app.fn(1)", "app", false, true},
		{"space around dot", "SET x = app . fn(1)", "app", false, true},
		{"doubled backtick in name", "SELECT `a``b`.t", "a`b", false, true},
		{"comment before the dot", "INSERT INTO `app` /* c */ .log VALUES (1)", "app", false, true},
		{"comment after the dot", "INSERT INTO app. /* c */ log VALUES (1)", "app", false, true},
		{"line comment before the dot", "INSERT INTO app -- c\n .log VALUES (1)", "app", false, true},
		{"no qualifier", "INSERT INTO log VALUES (1)", "app", false, false},
		{"other database", "INSERT INTO other.log VALUES (1)", "app", false, false},
		{"longer name with the prefix", "INSERT INTO app2.log VALUES (1)", "app", false, false},
		{"longer name with the suffix", "INSERT INTO myapp.log VALUES (1)", "app", false, false},
		{"table named like the db", "SELECT other.app.x", "app", false, false},
		{"column named like the db without a dot", "SELECT app FROM t", "app", false, false},
		{"db name in a string", "SET x = 'app.log'", "app", false, false},
		{"escaped quote in a string", `SET x = 'it\'s app.log'`, "app", false, false},
		{"doubled quote in a string", "SET x = 'it''s app.log'", "app", false, false},
		{"after a string", "SET x = 'a', y = app.fn()", "app", false, true},
		{"line comment", "SELECT 1 -- app.log\n", "app", false, false},
		{"hash comment", "SELECT 1 # app.log\n", "app", false, false},
		{"block comment", "SELECT 1 /* app.log */", "app", false, false},
		{"executable comment", "SELECT /*!50000 app.fn() */ 1", "app", false, true},
		{"double minus without a space is not a comment", "SELECT 1 --app.fn()", "app", false, true},
		{"user variable", "SET @app.x = 1", "app", false, false},
		{"case differs, case sensitive", "INSERT INTO APP.log VALUES (1)", "app", false, false},
		{"case differs, folded", "INSERT INTO APP.log VALUES (1)", "app", true, true},
		{"quoted case differs, folded", "INSERT INTO `App`.`log` VALUES (1)", "app", true, true},
		{"unterminated string", "SET x = 'app.log", "app", false, false},
		{"unterminated quoted name", "SELECT `app.log", "app", false, false},
		{"unterminated comment", "SELECT 1 /* app.log", "app", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MentionsDB(tt.stmt, tt.db, "", tt.fold); got != tt.want {
				t.Errorf("MentionsDB(%q, %q, %v) = %v, want %v", tt.stmt, tt.db, tt.fold, got, tt.want)
			}
		})
	}
}

// The sql_mode the object was created under decides how its text is read.
func TestMentionsDBSQLMode(t *testing.T) {
	tests := []struct {
		name string
		stmt string
		mode string
		want bool
	}{
		// A backslash ends nothing under NO_BACKSLASH_ESCAPES, so the string
		// closes at the second quote and the INSERT after it is code.
		{"backslash ends the string", `SET x = 'a\'; INSERT INTO app.log VALUES (1)`, "NO_BACKSLASH_ESCAPES", true},
		{"backslash escapes the quote by default", `SET x = 'a\'; INSERT INTO app.log VALUES (1)`, "", false},
		{"backslash among other modes", `SET x = 'a\'; INSERT INTO app.log VALUES (1)`, "STRICT_ALL_TABLES,NO_BACKSLASH_ESCAPES,ANSI_QUOTES", true},
		{"mode name inside another name", `SET x = 'a\'; INSERT INTO app.log VALUES (1)`, "X_NO_BACKSLASH_ESCAPES_Y", false},
		// A double-quoted name is an identifier under ANSI_QUOTES and a string
		// otherwise.
		{"ansi quoted names", `SELECT "app"."t"`, "ANSI_QUOTES", true},
		{"double-quoted string by default", `SELECT "app" . x`, "", false},
		{"ansi identifier has no backslash escape", `SELECT "a\" , 1 FROM app.t`, "ANSI_QUOTES", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MentionsDB(tt.stmt, "app", tt.mode, false); got != tt.want {
				t.Errorf("MentionsDB(%q, mode %q) = %v, want %v", tt.stmt, tt.mode, got, tt.want)
			}
		})
	}
}
