package naming

import "testing"

func TestClaim(t *testing.T) {
	seen := map[string]string{}
	if err := Claim(seen, "d.B.sql", `table "B" of database "d"`); err != nil {
		t.Fatal(err)
	}
	err := Claim(seen, "d.b.sql", `table "b" of database "d"`)
	want := `output file d.b.sql for table "b" of database "d" collides case-insensitively with the file for table "B" of database "d"`
	if err == nil || err.Error() != want {
		t.Errorf("Claim = %v, want %s", err, want)
	}
	// The first claim stays.
	if got := seen["d.b.sql"]; got != `table "B" of database "d"` {
		t.Errorf("seen = %q", got)
	}
}
