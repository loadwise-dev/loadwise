// Package perf is the performance analyzer. It owns the dispatch order and the report function; the rules live in
// internal/rules/perf and register on the hooks in order.go.
package perf

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const pillar = "performance"

func init() {
	rule.RegisterAnalyzer(rule.Analyzer{Pillar: pillar, AnalyzeFile: analyzeFile, Order: order, Accepts: accepts})
}

var reviewComments = rule.NewKey[bool]("perf.has-review-comments")

// report is `context.report` of scanFile.
func report(context *rule.Context, reported rule.Report) {
	node, ruleID, message := reported.Node, reported.RuleID, reported.Message
	contextualReason, details := reported.ContextualReason, reported.Details
	// Avoid constructing the caller graph for candidates that cannot be visible in this check.
	if context.Scan.ProofOnly(ruleID) && (details == nil || details.String("confidence") != "confirmed" ||
		!evidence.Matches(ruleID, details.String("confidenceReason"))) {
		// A service query can disambiguate a confirmed ID in another file.
		if ruleID != "unbounded-list-query" || details == nil || details.String("file") == "" || details.String("file") == context.FileName() {
			return
		}
	}
	start := context.Start(node)
	line, column := context.LineAndColumn(start)
	hasReviewComments := reviewComments.InFile(context, func() bool { return reportcontext.HasReviewMarkers(context.Text) })
	reason := ""
	if hasReviewComments {
		reason = analyzers.ReviewedReason(context, tsx.ECMALine(context.File, start), ruleID)
	}
	if reason == "" {
		reason = contextualReason
	}
	if reason == "" {
		reason = analyzers.RepeatedReviewContext(context, node, ruleID)
	}
	finding := rule.NewFinding(context.FileName(), line, column, ruleID, message)
	finding.SetIf(reason != "", "contextualReason", reason)
	finding.Assign(details)
	finding.Set("hotPath", analyzers.HotPathOf(context, node))
	// Limiting concurrent callbacks preserves the dependent writes and their round trips.
	dependentWrites := ruleID == "prisma-query-in-loop" && finding.String("confidenceReason") == evidence.PrismaDependentCreates
	if reportcontext.IsLoopRule(ruleID) && !dependentWrites {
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

// nodeHook is the hook scanFile runs for the node's own kind, or "" when it has none.
func nodeHook(node *ast.Node) rule.Hook {
	switch node.Kind {
	case ast.KindCallExpression:
		return HookCall
	case ast.KindPrefixUnaryExpression:
		return HookPrefixUnary
	case ast.KindTaggedTemplateExpression:
		return HookTaggedTemplate
	case ast.KindReturnStatement:
		return HookReturn
	case ast.KindNewExpression:
		return HookNew
	case ast.KindBinaryExpression:
		if node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			return HookAssignment
		}
	}
	return ""
}

func isBlockHookNode(node *ast.Node) bool {
	return node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile
}

// accepts reports whether scanFile calls the hook's entries on the node, whatever the file and the policy are.
func accepts(hook rule.Hook, node *ast.Node) bool {
	switch hook {
	case HookNode:
		// Union of the node kinds consumed by CheckFrontendNode and CheckPhase5PerfNode.
		// Descendants of other nodes are still visited, including arguments and callbacks.
		switch node.Kind {
		case ast.KindCallExpression, ast.KindImportDeclaration, ast.KindClassDeclaration,
			ast.KindJsxOpeningElement, ast.KindJsxSelfClosingElement,
			ast.KindFunctionDeclaration, ast.KindMethodDeclaration, ast.KindArrowFunction, ast.KindFunctionExpression,
			ast.KindForStatement, ast.KindForOfStatement, ast.KindForInStatement, ast.KindWhileStatement, ast.KindDoStatement:
			return true
		}
		return false
	case HookBlock:
		return isBlockHookNode(node)
	}
	return nodeHook(node) == hook
}

// Token nodes have no children and no performance hook consumes one.
// Match tsx.ForEachDescendant for synthetic casts around real JS expressions.
func walkForHooks(file *ast.SourceFile, visit func(*ast.Node)) {
	var walk ast.Visitor
	walk = func(node *ast.Node) bool {
		if node.Kind < ast.KindFirstNode {
			return false
		}
		if tsx.IsReparsedCast(node) {
			return node.ForEachChild(walk)
		}
		if tsx.IsReparsed(node) {
			return false
		}
		visit(node)
		return node.ForEachChild(walk)
	}
	walk(file.AsNode())
}

// analyzeFile is scanFile, on the branch a ts.Program takes (no forEachSourceCandidate).
func analyzeFile(context *rule.Context) {
	// A `vendor/` folder counts inside the project only: a checkout below one is still first-party code.
	if reportcontext.IsVendoredMinified(RelativeFile(context)) {
		return
	}
	context.Reporter = report
	const mongo, mongoNote = "@prisma/orm-mongo", "prisma8-mongo"
	if context.Program != nil && !context.Program.HasNote(mongoNote) {
		for _, dependency := range context.File.Imports() {
			if specifier := dependency.Text(); specifier == mongo || strings.HasPrefix(specifier, mongo+"/") {
				context.Program.NoteOnce(mongoNote, "Note: Prisma 8 MongoDB queries (@prisma/orm-mongo) are not checked by the Prisma performance rules.")
				break
			}
		}
	}
	runFullFileRules := !analyzers.IsTestSourceIn(context, context.FileName())
	checksBlocks := context.Scan.Policy.Has("parallelReads") && rule.HasEntries(HookBlock)
	walkForHooks(context.File, func(node *ast.Node) {
		if checksBlocks && isBlockHookNode(node) {
			context.RunNode(HookBlock, node)
		}
		if hook := nodeHook(node); hook != "" {
			context.RunNode(hook, node)
		}
		if runFullFileRules && accepts(HookNode, node) {
			context.RunNode(HookNode, node)
		}
	})
	context.RunFile(HookFileEnd)
	if runFullFileRules {
		context.RunFile(HookFileEndFull)
	}
	// The analyzer's own sort by line, column and rule id is left to Node: its compareFindings sort is stable, uses
	// the same keys after the file, and needs localeCompare.
}
