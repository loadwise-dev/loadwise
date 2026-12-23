package analyzers

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// rules/perf/requestnode implements these and sets them at start-up, which keeps this package free of an import
// cycle.
var (
	RelativeToProject     func(context *rule.Context) string
	IsTestSourceIn        func(context *rule.Context, fileName string) bool
	ReviewedReason        func(context *rule.Context, line int, ruleID string) string
	RepeatedReviewContext func(context *rule.Context, node *ast.Node, ruleID string) string
	HotPathOf             func(context *rule.Context, node *ast.Node) any
)

// IsVendoredMinified ignores a vendor directory above the checkout. Use the
// scan root, since a vendored package may have a project marker of its own.
func IsVendoredMinified(context *rule.Context) bool {
	file := context.FileName()
	if !reportcontext.IsVendoredMinified(file) {
		return false
	}
	root := context.Scan.Policy.ProjectDirectory()
	if root == "" {
		root = context.Scan.CurrentDirectory
	}
	return reportcontext.IsVendoredMinified(rule.RelativePosix(root, file))
}
