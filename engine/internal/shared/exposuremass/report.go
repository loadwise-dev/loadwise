package exposuremass

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const secondHopReason = "Reached through two calls; confirm the intermediate functions do not validate the value."

// ReportTraced reports a finding that rests on a traced request value; a second hop is contextual, as the design
// requires. A nil ContextualReason is the TypeScript's omitted argument.
func ReportTraced(context *model.SecurityRuleContext, report model.TracedReport) {
	reason := ""
	if report.Trace.Hops >= 2 {
		reason = secondHopReason
	}
	if report.ContextualReason != nil {
		reason = *report.ContextualReason
	}
	context.Report(report.Node, report.RuleID, report.Message, reason, rule.NewObject().Set("taint", report.Trace))
}
