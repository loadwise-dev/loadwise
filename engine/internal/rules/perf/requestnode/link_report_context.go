package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var reviewComments = rule.NewKey[[]reviewcomment.Comment]("request-node.review-comments")

// The analyzers cannot import this package, which imports them, so it hands them its report context at start-up.
func init() {
	analyzers.RelativeToProject = func(context *rule.Context) string {
		return RelativeToProject(context.FS(), context.FileName(), false)
	}
	analyzers.IsTestSourceIn = func(context *rule.Context, fileName string) bool {
		return IsTestSource(context.FS(), fileName)
	}
	analyzers.ReviewedReason = func(context *rule.Context, line int, ruleID string) string {
		reviews := reviewComments.InFile(context, func() []reviewcomment.Comment { return reviewcomment.Directives(context.File) })
		return ReviewedReasonIn(reviews, line, ruleID)
	}
	analyzers.RepeatedReviewContext = func(context *rule.Context, node *ast.Node, ruleID string) string {
		return RepeatedReviewContext(context, node, ruleID, context.File)
	}
	analyzers.HotPathOf = func(context *rule.Context, node *ast.Node) any {
		path := HotPathOf(context, node)
		return rule.NewObject().Set("rank", path.Rank).Set("reason", path.Reason)
	}
}
