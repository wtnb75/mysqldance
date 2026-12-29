//go:build !betterleaks_default

package scan

// A build without the betterleaks_default tag carries neither the betterleaks
// default rules nor the Expr filter evaluator, so that `go build` and
// `go install` need nothing fetched and do not grow.
var betterleaksData []byte

const betterleaksBuilt = false
