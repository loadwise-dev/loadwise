// Package sec is the security analyzer: lib/security/analyze.ts. It owns the walk, the dispatch by syntax kind and
// the report function; the rules live in internal/rules/sec and register on the hooks in order.go.
package sec

import (
	"encoding/json"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontext"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const pillar = "security"

func init() {
	rule.RegisterAnalyzer(rule.Analyzer{Pillar: pillar, AnalyzeFile: analyzeFile, Order: order, Accepts: accepts})
}

// movedRuleIDs is `new Set(movedRules)` of lib/security/rule-ids.ts: the moved rules keep the review reasons they had
// as performance rules (seed, benchmark and tooling sources).
// TODO(H-sec-core-project): MovedRules, once that unit exports the list.
var movedRuleIDs = map[string]bool{
	"drizzle-scope-unverified": true,
	"pg-dynamic-query-text":    true,
	"prisma-scope-unverified":  true,
}

// modelGroups is `modelGroups` of lib/shared/project-models.ts.
var modelGroups = []string{"sanitizers", "validators", "rateLimiters", "csrfProtections", "authChecks"}

var (
	reviewComments = rule.NewKey[bool]("sec.has-review-comments")
	reportedKeys   = rule.NewKey[map[string]bool]("sec.reported")
)

// declaresProjectModels is the condition of projectModels(program, policy) in project-models.ts under which it builds
// a ProjectModels: `policy.security.models` has a non-empty list in some group.
func declaresProjectModels(policy *rule.Policy) bool {
	if policy == nil {
		return false
	}
	var security struct {
		Models map[string]json.RawMessage `json:"models"`
	}
	raw, ok := policy.Data["security"]
	if !ok || json.Unmarshal(raw, &security) != nil {
		return false
	}
	for _, group := range modelGroups {
		var entries []json.RawMessage
		if json.Unmarshal(security.Models[group], &entries) == nil && len(entries) > 0 {
			return true
		}
	}
	return false
}

// fileTestSourceReason is `fileContext.testSourceReason` of createFileContext: "Test or example source." when the
// file is a test, fixture, sample, story or seed source, "" otherwise. Until LinkFileTestSourceReason is called the
// engine reports the file as blocked by H-sec-core.
var fileTestSourceReason = func(context *rule.Context) string {
	panic(rule.NotPorted("H-sec-core", "CreateFileContext"))
}

// LinkFileTestSourceReason gives the analyzer createFileContext of H-sec-core. The analyzer cannot import that
// package itself: it sits on top of the performance rules, so a build of one unit would link all of them.
// registry/link_H_sec_core.go makes the call in every build that holds H-sec-core.
func LinkFileTestSourceReason(reason func(context *rule.Context) string) {
	fileTestSourceReason = reason
}

// declaredProtectionReason is declaredProtectionReason of project-models.ts: the reason for a finding that a function
// declared under `security.models` covers.
func declaredProtectionReason(context *rule.Context, node *ast.Node, ruleID string, details *rule.Object) string {
	// TODO(H-sec-core-project): DeclaredProtectionReason, ProjectModels and ObserveTaint.
	panic(rule.NotPorted("H-sec-core-project", "DeclaredProtectionReason"))
}

// traceSteps is `traced.steps` of a trace result: a *model.Trace, or an object with a steps key. reported is false
// for the TS `undefined` (a nil trace), which leaves the finding without a trace.
func traceSteps(traced any) (steps any, reported bool) {
	switch trace := traced.(type) {
	case nil:
		return nil, false
	case *model.Trace:
		if trace == nil {
			return nil, false
		}
		listed := make([]any, len(trace.Steps))
		for index, step := range trace.Steps {
			listed[index] = rule.NewObject().Set("file", step.File).Set("line", step.Line).Set("text", step.Text)
		}
		return listed, true
	case *rule.Object:
		steps, _ := trace.Get("steps")
		return steps, true
	}
	panic(rule.NotPorted("H-taint-call", "Trace"))
}

// report is `context.report` of createAnalyzer: details.taint (a trace result) becomes finding.trace; other details
// are copied onto the finding.
func report(context *rule.Context, node *ast.Node, ruleID string, message string, contextualReason string, details *rule.Object) {
	start := context.Start(node)
	key := jskit.NumberToString(float64(start)) + ":" + ruleID
	reported := reportedKeys.InFile(context, func() map[string]bool { return map[string]bool{} })
	if reported[key] {
		return
	}
	reported[key] = true
	line, character := tsx.ECMALineAndCharacter(context.File, start)
	hasReviewComments := reviewComments.InFile(context, func() bool { return reportcontext.HasReviewMarkers(context.Text) })
	reason := ""
	if hasReviewComments {
		reason = reportcontext.ReviewedReason(context, line, ruleID)
	}
	// A declared function that covers the finding is named ahead of the rule's own context.
	if reason == "" && declaresProjectModels(context.Scan.Policy) {
		reason = declaredProtectionReason(context, node, ruleID, details)
	}
	if reason == "" {
		reason = contextualReason
	}
	if reason == "" {
		if movedRuleIDs[ruleID] {
			reason = reportcontext.RepeatedReviewContext(context, node, ruleID)
		} else {
			reason = fileTestSourceReason(context)
		}
	}
	finding := rule.NewFinding(context.FileName(), line+1, character+1, ruleID, message)
	finding.SetIf(reason != "", "contextualReason", reason)
	rest := details
	var traced any
	if details != nil {
		rest = details.Clone()
		if value, ok := rest.Get("taint"); ok {
			traced = value
		}
		rest.Delete("taint")
	}
	finding.Assign(rest)
	// `if (traced)`: the trace is an object, so any present value is truthy.
	if steps, reported := traceSteps(traced); reported {
		finding.Set("trace", steps)
	}
	finding.Set("hotPath", reportcontext.HotPathOf(context, node))
	context.Emit(finding)
}

// hookOf is `dispatch.get(node.kind)`: the hook that holds the checks of the node's kind.
func hookOf(kind ast.Kind) (rule.Hook, bool) {
	switch kind {
	case ast.KindSourceFile:
		return HookSourceFile, true
	case ast.KindCallExpression:
		return HookCall, true
	case ast.KindNewExpression:
		return HookNew, true
	case ast.KindPropertyAssignment:
		return HookPropertyAssignment, true
	case ast.KindShorthandPropertyAssignment:
		return HookShorthandPropertyAssignment, true
	case ast.KindTaggedTemplateExpression:
		return HookTaggedTemplate, true
	case ast.KindBinaryExpression:
		return HookBinary, true
	case ast.KindStringLiteral:
		return HookStringLiteral, true
	case ast.KindNoSubstitutionTemplateLiteral:
		return HookNoSubstitutionTemplate, true
	case ast.KindTemplateHead:
		return HookTemplateHead, true
	case ast.KindTemplateMiddle:
		return HookTemplateMiddle, true
	case ast.KindTemplateTail:
		return HookTemplateTail, true
	case ast.KindPropertyAccessExpression:
		return HookPropertyAccess, true
	case ast.KindElementAccessExpression:
		return HookElementAccess, true
	case ast.KindImportSpecifier:
		return HookImportSpecifier, true
	case ast.KindReturnStatement:
		return HookReturn, true
	case ast.KindArrowFunction:
		return HookArrowFunction, true
	case ast.KindJsxAttribute:
		return HookJsxAttribute, true
	case ast.KindMethodDeclaration:
		return HookMethodDeclaration, true
	}
	return "", false
}

// accepts reports whether the walk of analyzeFile calls the hook's entries on the node.
func accepts(hook rule.Hook, node *ast.Node) bool {
	dispatched, ok := hookOf(node.Kind)
	return ok && dispatched == hook
}

// analyzeFile is analyzeFile of lib/security/analyze.ts. It has no declaration-file, vendored or test-source guard:
// every file of the program is walked.
func analyzeFile(context *rule.Context) {
	// `projectModels(program, policy)` runs before the walk: it resolves the declarations of `security.models`.
	if declaresProjectModels(context.Scan.Policy) {
		// TODO(H-sec-core-project): ProjectModels (CreateProjectModels, RecordModelUsage), built once per program.
		panic(rule.NotPorted("H-sec-core-project", "ProjectModels"))
	}
	context.Reporter = report
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if hook, ok := hookOf(node.Kind); ok {
			context.RunNode(hook, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(context.File.AsNode())
	findings := context.Findings()
	jskit.SortStable(findings, func(left *rule.Finding, right *rule.Finding) int {
		if left.Line() != right.Line() {
			return left.Line() - right.Line()
		}
		if left.Column() != right.Column() {
			return left.Column() - right.Column()
		}
		return jskit.LocaleCompare(left.RuleID(), right.RuleID())
	})
	context.SetFindings(findings)
}
