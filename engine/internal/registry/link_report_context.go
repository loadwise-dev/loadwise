//go:build !lwonly || lwonly_R_perf_request_node

package registry

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func init() {
	analyzers.RelativeToProject = func(context *rule.Context) string {
		return requestnode.RelativeToProject(context.FS(), context.FileName(), false)
	}
	analyzers.IsTestSourceIn = func(context *rule.Context, fileName string) bool {
		return requestnode.IsTestSource(context.FS(), fileName)
	}
	analyzers.ReviewedReason = func(context *rule.Context, line int, ruleID string) string {
		return requestnode.ReviewedReason(context.File, line, ruleID)
	}
	analyzers.RepeatedReviewContext = func(context *rule.Context, node *ast.Node, ruleID string) string {
		return requestnode.RepeatedReviewContext(context, node, ruleID, context.File)
	}
	analyzers.HotPathOf = func(context *rule.Context, node *ast.Node) any {
		path := requestnode.HotPathOf(context, node)
		return rule.NewObject().Set("rank", path.Rank).Set("reason", path.Reason)
	}
}
