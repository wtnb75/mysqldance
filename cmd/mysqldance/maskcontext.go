package main

import (
	"flag"
	"fmt"

	"mysqldance/internal/mask"
)

// checkMaskContext refuses a bad --mask-context before anything is read or
// written. An empty value counts when the flag was given, so it is told from
// not giving the flag by visiting the flags that were set.
func checkMaskContext(fs *flag.FlagSet, name string) error {
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "mask-context" })
	if !given {
		return nil
	}
	if err := mask.CheckContextName(name); err != nil {
		return fmt.Errorf("--mask-context: %w", err)
	}
	return nil
}

// withMaskContext returns the salt of the context; with no context it is the
// salt itself.
func withMaskContext(salt mask.Salt, name string) (mask.Salt, error) {
	if name == "" {
		return salt, nil
	}
	derived, err := salt.WithContext(name)
	if err != nil {
		return mask.Salt{}, fmt.Errorf("--mask-context: %w", err)
	}
	return derived, nil
}
