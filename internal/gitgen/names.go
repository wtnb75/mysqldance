package gitgen

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var managed = regexp.MustCompile(`^(daily/\d{4}-\d{2}-\d{2}|weekly/\d{4}-W\d{2})$`)

// DailyBranch is the name of the branch of the day t falls on in UTC.
func DailyBranch(t time.Time) string {
	return t.UTC().Format("daily/2006-01-02")
}

// WeeklyBranch is the name of the branch of the ISO week t falls on in UTC. The
// year is the ISO year, so the last days of December can belong to the first
// week of the next year and the first days of January to week 52 or 53.
func WeeklyBranch(t time.Time) string {
	year, week := t.UTC().ISOWeek()
	return fmt.Sprintf("weekly/%04d-W%02d", year, week)
}

// IsManagedBranch reports whether name is a generation branch of this tool.
// Only such branches are ever read for deletion or pushed.
func IsManagedBranch(name string) bool {
	return managed.MatchString(name)
}

// IsWeeklyBranch reports whether name is a managed weekly branch.
func IsWeeklyBranch(name string) bool {
	return IsManagedBranch(name) && strings.HasPrefix(name, "weekly/")
}
