//go:build !betterleaks_default

package scan

import "errors"

// filterExpr is unused without the betterleaks_default tag: a filter is an
// error at load time and expr is not linked into the build.
type filterExpr struct{}

func compileFilter(string, bool) (*filterExpr, error) {
	return nil, errors.New("filter needs the Expr evaluator of the betterleaks_default build; build with -tags betterleaks_default")
}

func (*filterExpr) skip(map[string]any) (bool, error) {
	return false, errors.New("filter needs the Expr evaluator of the betterleaks_default build; build with -tags betterleaks_default")
}
