// Package perf is the performance analyzer: lib/performance/analyze.ts. It owns the dispatch order and the report
// function; the rules live in internal/rules/perf and register on the hooks in order.go.
package perf

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontext"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const pillar = "performance"

func init() {
	rule.RegisterAnalyzer(rule.Analyzer{Pillar: pillar, AnalyzeFile: analyzeFile, Order: order})
}

var reviewComments = rule.NewKey[bool]("perf.has-review-comments")

// report is `context.report` of scanFile.
func report(context *rule.Context, node *ast.Node, ruleID string, message string, contextualReason string, details *rule.Object) {
	start := context.Start(node)
	line, column := context.LineAndColumn(start)
	hasReviewComments := reviewComments.InFile(context, func() bool { return reportcontext.HasReviewMarkers(context.Text) })
	reason := ""
	if hasReviewComments {
		reason = reportcontext.ReviewedReason(context, tsx.ECMALine(context.File, start), ruleID)
	}
	if reason == "" {
		reason = contextualReason
	}
	if reason == "" {
		reason = reportcontext.RepeatedReviewContext(context, node, ruleID)
	}
	finding := rule.NewFinding(context.FileName(), line, column, ruleID, message)
	finding.SetIf(reason != "", "contextualReason", reason)
	finding.Assign(details)
	finding.Set("hotPath", reportcontext.HotPathOf(context, node))
	if reportcontext.IsLoopRule(ruleID) {
		finding.Set("impact", reportcontext.LoopImpact(context))
	}
	context.Emit(finding)
}

// RelativeFile is `relativeFile` of scanFile: the file below the policy's project directory, or the file name.
func RelativeFile(context *rule.Context) string {
	if directory := context.Scan.Policy.ProjectDirectory(); directory != "" {
		return rule.RelativePosix(directory, context.FileName())
	}
	return context.FileName()
}

// analyzeFile is scanFile, on the branch a ts.Program takes (no forEachSourceCandidate).
func analyzeFile(context *rule.Context) {
	// A `vendor/` folder counts inside the project only: a checkout below one is still first-party code.
	if reportcontext.IsVendoredMinified(RelativeFile(context)) {
		return
	}
	context.Reporter = report
	runFullFileRules := !reportcontext.IsTestSourceIn(context, context.FileName())
	checksBlocks := context.Scan.Policy.Has("parallelReads") && rule.HasEntries(HookBlock)
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if checksBlocks && (node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile) {
			context.RunNode(HookBlock, node)
		}
		switch node.Kind {
		case ast.KindCallExpression:
			context.RunNode(HookCall, node)
		case ast.KindPrefixUnaryExpression:
			context.RunNode(HookPrefixUnary, node)
		case ast.KindTaggedTemplateExpression:
			context.RunNode(HookTaggedTemplate, node)
		case ast.KindReturnStatement:
			context.RunNode(HookReturn, node)
		case ast.KindNewExpression:
			context.RunNode(HookNew, node)
		case ast.KindBinaryExpression:
			if node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
				context.RunNode(HookAssignment, node)
			}
		}
		if runFullFileRules {
			context.RunNode(HookNode, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(context.File.AsNode())
	context.RunFile(HookFileEnd)
	if runFullFileRules {
		context.RunFile(HookFileEndFull)
	}
	// The analyzer's own sort by line, column and rule id is left to Node: its compareFindings sort is stable, uses
	// the same keys after the file, and needs localeCompare.
}
