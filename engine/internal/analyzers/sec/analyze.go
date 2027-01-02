// Package sec is the security analyzer. It owns the walk, the dispatch by syntax kind and the report function; the
// rules live in internal/rules/sec and register on the hooks in order.go.
package sec

import (
	"encoding/json"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const pillar = "security"

func init() {
	rule.RegisterAnalyzer(rule.Analyzer{
		Pillar: pillar, AnalyzeFile: analyzeFile, Order: order, Accepts: accepts, TakeModelUsage: takeModelUsage,
	})
}

// modelUsageOf returns the model usage of the scan and is linked by O-sec-exposure; nil records nothing.
var modelUsageOf func() []json.RawMessage

func takeModelUsage() []json.RawMessage {
	if modelUsageOf == nil {
		return nil
	}
	return modelUsageOf()
}

// LinkModelUsage gives the analyzer takeModelUsage of O-sec-exposure, for the modelUsage of each program outcome.
func LinkModelUsage(take func() []json.RawMessage) {
	modelUsageOf = take
}

// movedRuleIDs are the rules that moved from the performance checker: they keep the review reasons they had there
// (seed, benchmark and tooling sources).
// TODO(H-sec-core-project): MovedRules, once that unit exports the list.
var movedRuleIDs = map[string]bool{
	"drizzle-scope-unverified": true,
	"pg-dynamic-query-text":    true,
	"prisma-scope-unverified":  true,
}

// modelGroups is `modelGroups` of lib/shared/project-models.ts.
var modelGroups = []string{"sanitizers", "validators", "rateLimiters", "csrfProtections", "authChecks"}

type reportKey struct {
	start  int
	ruleID string
}

var (
	reviewComments = rule.NewKey[bool]("sec.has-review-comments")
	reportedKeys   = rule.NewKey[map[reportKey]bool]("sec.reported")
	hasModels      = rule.NewKey[bool]("sec.has-project-models")
)

func hasProjectModels(scan *rule.Scan) bool {
	return hasModels.InScan(scan, func() bool { return declaresProjectModels(scan.Policy) })
}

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
// file is a test, fixture, sample, story or seed source, "" otherwise. A build that never calls
// LinkFileTestSourceReason is broken, so the analyzer stops.
var fileTestSourceReason = func(context *rule.Context) string {
	panic("analyzers/sec: LinkFileTestSourceReason was not called")
}

// LinkFileTestSourceReason gives the analyzer createFileContext of H-sec-core. The analyzer cannot import that
// package itself: it sits on top of the performance rules, so a build of one unit would link all of them.
// registry/link_H_sec_core.go makes the call in every build that holds H-sec-core.
func LinkFileTestSourceReason(reason func(context *rule.Context) string) {
	fileTestSourceReason = reason
	linkedTestSourceReason = true
}

var linkedTestSourceReason bool

// securityContextOf is the `context` analyzeFile builds for a file and hands every check: fileContext, libraryCall,
// the file's taint (observed when `security.models` is declared) and the project models. O-sec-exposure builds it;
// until LinkSecurityContext is called it is nil.
var securityContextOf func(context *rule.Context) *model.SecurityRuleContext

// declaredProtectionReason is the reason for a finding that a function declared under `security.models` covers, ""
// when none does.
var declaredProtectionReason = func(context *rule.Context, node *ast.Node, ruleID string, details *rule.Object) string {
	panic("analyzers/sec: LinkSecurityContext was not called")
}

// LinkSecurityContext gives the analyzer the per-file context of O-sec-exposure (createAnalyzer's `context`, with
// projectModels and observeTaint) and its declared-protection reason. registry/link_O_sec_exposure.go makes the call in
// every build that holds O-sec-exposure.
func LinkSecurityContext(
	contextOf func(context *rule.Context) *model.SecurityRuleContext,
	declared func(context *rule.Context, node *ast.Node, ruleID string, details *rule.Object) string,
) {
	securityContextOf = contextOf
	declaredProtectionReason = declared
}

// SecurityContext is the context the analyzer hands the checks of the file, when a build links it. A rule unit that
// builds its own context uses this one when present, so every check of a file shares one fileContext, one
// libraryCall cache and one taint.
func SecurityContext(context *rule.Context) (*model.SecurityRuleContext, bool) {
	if securityContextOf == nil || context.Program == nil {
		return nil, false
	}
	return securityContextOf(context), true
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
	panic("analyzers/sec: unexpected trace value type")
}

// report is `context.report` of createAnalyzer: details.taint (a trace result) becomes finding.trace; other details
// are copied onto the finding.
func report(context *rule.Context, call rule.Report) {
	node, ruleID, message := call.Node, call.RuleID, call.Message
	contextualReason, details := call.ContextualReason, call.Details
	start := context.Start(node)
	key := reportKey{start: start, ruleID: ruleID}
	reported := reportedKeys.InFile(context, func() map[reportKey]bool { return map[reportKey]bool{} })
	if reported[key] {
		return
	}
	reported[key] = true
	line, character := tsx.ECMALineAndCharacter(context.File, start)
	hasReviewComments := reviewComments.InFile(context, func() bool { return reportcontext.HasReviewMarkers(context.Text) })
	reason := ""
	if hasReviewComments {
		reason = analyzers.ReviewedReason(context, line, ruleID)
	}
	// A declared function that covers the finding is named ahead of the rule's own context.
	if reason == "" && hasProjectModels(context.Scan) {
		reason = declaredProtectionReason(context, node, ruleID, details)
	}
	if reason == "" {
		reason = contextualReason
	}
	if reason == "" {
		if movedRuleIDs[ruleID] {
			reason = analyzers.RepeatedReviewContext(context, node, ruleID)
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
	finding.Set("hotPath", analyzers.HotPathOf(context, node))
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

// kindHooks maps the ts.SyntaxKind names a security module keys its checks by to their hooks.
var kindHooks = map[string]rule.Hook{
	"SourceFile":                    HookSourceFile,
	"CallExpression":                HookCall,
	"NewExpression":                 HookNew,
	"PropertyAssignment":            HookPropertyAssignment,
	"ShorthandPropertyAssignment":   HookShorthandPropertyAssignment,
	"TaggedTemplateExpression":      HookTaggedTemplate,
	"BinaryExpression":              HookBinary,
	"StringLiteral":                 HookStringLiteral,
	"NoSubstitutionTemplateLiteral": HookNoSubstitutionTemplate,
	"TemplateHead":                  HookTemplateHead,
	"TemplateMiddle":                HookTemplateMiddle,
	"TemplateTail":                  HookTemplateTail,
	"PropertyAccessExpression":      HookPropertyAccess,
	"ElementAccessExpression":       HookElementAccess,
	"ImportSpecifier":               HookImportSpecifier,
	"ReturnStatement":               HookReturn,
	"ArrowFunction":                 HookArrowFunction,
	"JsxAttribute":                  HookJsxAttribute,
	"MethodDeclaration":             HookMethodDeclaration,
}

// HookOfKindName is the hook that holds the checks a security module lists under a ts.SyntaxKind name.
func HookOfKindName(name string) (rule.Hook, bool) {
	hook, ok := kindHooks[name]
	return hook, ok
}

// analyzeFile has no declaration-file, vendored or test-source guard: every file of the program is walked.
func analyzeFile(context *rule.Context) {
	analyzeWith(context, context.RunNode)
}

// AnalyzeWith is analyzeFile with only the entries of `checks`, in their order, on each hook.
func AnalyzeWith(checks map[rule.Hook][]*rule.Entry) func(context *rule.Context) {
	return func(context *rule.Context) {
		analyzeWith(context, func(hook rule.Hook, node *ast.Node) {
			for _, entry := range checks[hook] {
				if context.Enabled(entry) {
					entry.Node(context, node)
				}
			}
		})
	}
}

var proofOnly = rule.NewKey[map[*rule.Entry]bool]("sec.proof-only-entries")

// proofOnlyEntries are the entries that report nothing but rules a default report shows with a proof alone. report
// gives their findings in a test source a contextual reason, which hides them. The moved rules keep other reasons.
func proofOnlyEntries(scan *rule.Scan) map[*rule.Entry]bool {
	return proofOnly.InScan(scan, func() map[*rule.Entry]bool {
		entries := map[*rule.Entry]bool{}
		for hook := range order {
			for _, entry := range rule.Entries(hook) {
				entries[entry] = len(entry.Rules) > 0 && !slices.ContainsFunc(entry.Rules, func(ruleID string) bool {
					return movedRuleIDs[ruleID] || !scan.ProofOnly(ruleID) && !scan.SkipRules[ruleID]
				})
			}
		}
		return entries
	})
}

func analyzeWith(context *rule.Context, run func(hook rule.Hook, node *ast.Node)) {
	// The context is built before the walk: createFileContext and `projectModels(program, policy)`, which resolves the
	// declarations of `security.models`.
	if _, linked := SecurityContext(context); !linked && hasProjectModels(context.Scan) {
		panic("analyzers/sec: LinkSecurityContext was not called for project models")
	}
	context.Reporter = report
	if len(context.Scan.ProofOnlyRules) > 0 && linkedTestSourceReason && fileTestSourceReason(context) != "" {
		context.Unshown = proofOnlyEntries(context.Scan)
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if hook, ok := hookOf(node.Kind); ok {
			run(hook, node)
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
