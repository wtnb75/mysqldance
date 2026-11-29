//go:build !gitleaks_default

package scan

// A build without the gitleaks_default tag carries no standard rules, so that
// `go build` and `go install` need nothing fetched.
var defaultRulesData []byte

const defaultRulesBuilt = false
