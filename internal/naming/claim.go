package naming

import (
	"fmt"
	"strings"
)

// Claim records the output file name of what in seen, and fails if a file in
// seen has the same name ignoring case; then seen is not changed. The dump and
// mysqldance check (C10) both decide a collision with it.
func Claim(seen map[string]string, name, what string) error {
	// Escaped names are ASCII, so lower-casing is exact. With CaseSafe, two
	// names that differ only in case no longer give names that differ only in case.
	key := strings.ToLower(name)
	if prev, ok := seen[key]; ok {
		return fmt.Errorf("output file %s for %s collides case-insensitively with the file for %s", name, what, prev)
	}
	seen[key] = what
	return nil
}
