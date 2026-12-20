// Port of lib/security/exposure/report.ts.
package exposuremass

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const secondHopReason = "Reached through two calls; confirm the intermediate functions do not validate the value."

// ReportTraced reports a finding that rests on a traced request value; a second hop is contextual, as the design
// requires. A nil contextualReason is the TypeScript's omitted argument.
// loadwise-reviewed long-parameter-list -- mirrors the positional shape of context.report (node, ruleId, message, reason) plus the trace; every security rule calls it positionally and the optional reason is the only trailing argument
func ReportTraced(context *model.SecurityRuleContext, node *ast.Node, ruleID string, message string, traced *model.Trace, contextualReason *string) {
	reason := ""
	if traced.Hops >= 2 {
		reason = secondHopReason
	}
	if contextualReason != nil {
		reason = *contextualReason
	}
	context.Report(node, ruleID, message, reason, rule.NewObject().Set("taint", traced))
}
