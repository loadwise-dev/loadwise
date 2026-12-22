package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// The analyzers cannot import this package, which imports them, so it hands them its report context at start-up.
func init() {
	analyzers.RelativeToProject = func(context *rule.Context) string {
		return RelativeToProject(context.FS(), context.FileName(), false)
	}
	analyzers.IsTestSourceIn = func(context *rule.Context, fileName string) bool {
		return IsTestSource(context.FS(), fileName)
	}
	analyzers.ReviewedReason = func(context *rule.Context, line int, ruleID string) string {
		return ReviewedReason(context.File, line, ruleID)
	}
	analyzers.RepeatedReviewContext = func(context *rule.Context, node *ast.Node, ruleID string) string {
		return RepeatedReviewContext(context, node, ruleID, context.File)
	}
	analyzers.HotPathOf = func(context *rule.Context, node *ast.Node) any {
		path := HotPathOf(context, node)
		return rule.NewObject().Set("rank", path.Rank).Set("reason", path.Reason)
	}
}
