package dumpread

import (
	"strings"
	"testing"

	"mysqldance/internal/datafile"
)

// A data file of --target mysql is one transaction (B-243); the files written
// before that, and with --no-transaction, have none and are still read.
func TestReadsATransaction(t *testing.T) {
	insert := "INSERT INTO `users` (`id`, `mail`) VALUES\n(1,'a'),\n(2,'b');\n"
	for name, body := range map[string]string{
		"wrapped": "START TRANSACTION;\n" + insert + "COMMIT;\n",
		"plain":   insert,
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeDump(t, map[string]string{
				"app.00-schema.sql":     schemaFile(createUsers),
				"app.10-data.users.sql": datafile.Header("app") + body,
			})
			got, err := readAll(t, dir, "users", []string{"mail"})
			if err != nil || len(got) != 2 || got[0][0] != "a" || got[1][0] != "b" {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestTransactionLineInsideAnInsertIsAnError(t *testing.T) {
	for _, line := range []string{"START TRANSACTION;", "COMMIT;"} {
		dir := writeDump(t, map[string]string{
			"app.00-schema.sql": schemaFile(createUsers),
			"app.10-data.users.sql": datafile.Header("app") +
				"INSERT INTO `users` (`id`, `mail`) VALUES\n(1,'a'),\n" + line + "\n(2,'b');\n",
		})
		_, err := readAll(t, dir, "users", []string{"mail"})
		if err == nil || !strings.Contains(err.Error(), "inside an INSERT") {
			t.Errorf("%s: err = %v, want one saying it is inside an INSERT", line, err)
		}
	}
}
