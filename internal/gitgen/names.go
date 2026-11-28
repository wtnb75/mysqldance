package gitgen

import (
	"regexp"
	"time"
)

var managed = regexp.MustCompile(`^daily/\d{4}-\d{2}-\d{2}$`)

// DailyBranch is the name of the branch of the day t falls on in UTC.
func DailyBranch(t time.Time) string {
	return t.UTC().Format("daily/2006-01-02")
}

// IsManagedBranch reports whether name is a generation branch of this tool.
// Only such branches are ever read for deletion or pushed.
func IsManagedBranch(name string) bool {
	return managed.MatchString(name)
}
