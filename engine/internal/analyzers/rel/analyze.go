// Package rel is the reliability analyzer: lib/reliability/analyze.ts. Its rules are file-level functions that
// return findings; they register on HookFile in the order analyzeFile spreads their results.
package rel

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
)

const pillar = "reliability"

// HookFile runs once per file. Entries emit `{ file, line, column, ruleId, message, ... }` objects with
// context.Emit, as the TypeScript functions return them; `file` is the project-relative name (RelativeFile).
const HookFile rule.Hook = "rel.file"

// order is the order analyzeFile concatenates the checks in. A name is the module below lib/reliability, `#`, and the
// function.
var order = map[rule.Hook][]string{
	HookFile: {
		"swallowed-errors#checkSwallowedErrors",
		"sql-insert-terminator#checkInsertTerminators",
		"suspicious-logic#checkSuspiciousLogic",
		"boundary-access#checkBoundaryAccess",
		"json-cast#checkJsonCasts",
		"resource-leaks#checkResourceLeaks",
		"same-file-io#checkSameFileStreams",
		"short-write#checkDiscardedWriteCounts",
		"test-cleanup-after-await#checkTestCleanupAfterAwait",
		"child-process#checkChildProcesses",
		"error-values#checkErrorValues",
		"react-bugs#checkReactBugs",
		"switch-exhaustive#checkSwitchExhaustive",
		"pool-timeout#checkPoolTimeout",
		"uncaught-exception#checkUncaughtException",
		"parse-failure-reset#checkParseFailureReset",
		"lossy-text-rewrite#checkLossyTextRewrite",
		"crlf-line-split#checkCrlfLineSplit",
		"promise-usage#checkPromiseUsage",
		"default-numeric-sort#checkDefaultNumericSorts",
		"client-env-unavailable#checkClientEnvUnavailable",
	},
}

func init() {
	rule.RegisterAnalyzer(rule.Analyzer{Pillar: pillar, AnalyzeFile: analyzeFile, Order: order})
}

// RelativeFile is `file` of analyzeFile: normalizeSlashes(relativeToProject(sourceFile.fileName)).
func RelativeFile(context *rule.Context) string {
	if context.ReportedAs != "" {
		return context.ReportedAs
	}
	return analyzers.RelativeToProject(context)
}

// analyzeFile is analyzeFile of lib/reliability/analyze.ts.
func analyzeFile(context *rule.Context) {
	if context.File.IsDeclarationFile || reportcontext.IsVendoredMinified(context.FileName()) {
		return
	}
	context.RunFile(HookFile)
	hasReviewComments := reportcontext.HasReviewMarkers(context.Text)
	for _, finding := range context.Findings() {
		// `{ ...finding, file: sourceFile.fileName, ...(reason && { contextualReason: reason }) }`
		finding.Set("file", context.FileName())
		if !hasReviewComments {
			continue
		}
		line := finding.Line()
		if _, hasLine := finding.Get("line"); !hasLine {
			line = 1
		}
		if reason := analyzers.ReviewedReason(context, line-1, finding.RuleID()); reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
}
