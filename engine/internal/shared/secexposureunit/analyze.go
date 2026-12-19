// Port of lib/security/analyze.ts.
// Runs every registered security check over one source file: one full syntax walk, dispatched by
// node kind.
package secexposureunit

import (
	"fmt"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptosecrets"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/filesindex"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/scopedrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/scopemongoose"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreproject"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontext"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintcall"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const unitID = "O-sec-exposure"

// registeredModules is the list of modules analyze.ts runs, in its order. Each module exports { checks: { <ts.SyntaxKind
// name>: [(node, context) => void] } }. A rule group adds its checks to its own index.cjs; a new group is added to this
// list. A function, because the namespaces of the rule packages are filled in by their init functions.
func registeredModules() []model.SecurityCheckModule {
	return []model.SecurityCheckModule{
		filesindex.Namespace,
		scopemongoose.QueryPolicyNamespace,
		scopedrizzle.DrizzlePolicyNamespace,
		scopedrizzle.KyselyPolicyNamespace,
		ormPoliciesModule(),
		injectionModule(),
		requestForgeryModule(),
		authCryptoModule(),
		exposureModule(),
		authcryptosecrets.Namespace,
	}
}

// syntaxKindNamed is `ts.SyntaxKind[name]`; ok is false when `name` is not a syntax kind.
func syntaxKindNamed(name string) (kind ast.Kind, ok bool) {
	for candidate := ast.Kind(0); candidate < ast.KindCount; candidate++ {
		if strings.TrimPrefix(candidate.String(), "Kind") == name {
			return candidate, true
		}
	}
	return 0, false
}

func checksByKind(modules []model.SecurityCheckModule) map[ast.Kind][]model.SecurityCheck {
	byKind := map[ast.Kind][]model.SecurityCheck{}
	for _, module := range modules {
		if module.Checks == nil {
			continue
		}
		module.Checks.Each(func(kindName string, kindChecks []model.SecurityCheck) {
			kind, ok := syntaxKindNamed(kindName)
			if !ok {
				panic("Unknown syntax kind in security checks: " + kindName)
			}
			byKind[kind] = append(append([]model.SecurityCheck{}, byKind[kind]...), kindChecks...)
		})
	}
	return byKind
}

// LocatedFinding is a finding as the analyzer builds it: the position is always known.
type LocatedFinding = rule.Finding

// Analyzer is analyzeFile(program, sourceFile, policy) for a set of modules.
type Analyzer func(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*LocatedFinding

// analysisState is what createAnalyzer's analyzeFile keeps for one file: the reported set, the review-comment answer,
// the project models and the rule context it hands the checks.
type analysisState struct {
	reported            map[string]bool
	hasReviewComments   bool
	reviewCommentsKnown bool
	models              *coreproject.ProjectModels
	security            *model.SecurityRuleContext
}

var analysisStates = rule.NewKey[*analysisState]("secexposureunit.analysis")

// lazyTaint is `get taint()` of the context: createTaint(program), built on first use because most files have no sink.
type lazyTaint struct {
	context *rule.Context
}

func (lazy lazyTaint) api() model.TaintApi {
	return *taintcall.CreateTaint(lazy.context.Program.TS)
}

func (lazy lazyTaint) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	return lazy.api().Trace(expression, sinkKind, parameterModel)
}

func (lazy lazyTaint) IsUntracedParameter(expression *ast.Node) bool {
	return lazy.api().IsUntracedParameter(expression)
}

func (lazy lazyTaint) UrlControl(expression *ast.Node) *model.UrlControl {
	return lazy.api().UrlControl(expression)
}

// analysisStateOf builds the per-file part of analyzeFile: the `context` object the checks receive.
func analysisStateOf(context *rule.Context) *analysisState {
	return analysisStates.InFile(context, func() *analysisState {
		state := &analysisState{reported: map[string]bool{}}
		// Undefined unless the config declares project functions under `security.models`.
		state.models = ProjectModels(context.Program.TS, context.Scan.Policy)
		libraryCalls := map[*ast.Node]*model.LibraryCall{}
		fileContext := seccore.CreateFileContext(context)
		var taint model.TaintApi = lazyTaint{context: context}
		if state.models != nil {
			taint = authcryptosecrets.ObserveTaint(taint)
		}
		state.security = &model.SecurityRuleContext{
			Context: context,
			FileContext: &model.FileContext{
				IsTestSource:            fileContext.IsTestSource(),
				TestSourceReason:        fileContext.TestSourceReason(),
				UnderNonProductionGuard: fileContext.UnderNonProductionGuard,
			},
			Taint: taint,
			// Many checks ask about the same call, and the type tier behind the answer is the costly part of a scan.
			LibraryCall: func(call *ast.Node) *model.LibraryCall {
				found, known := libraryCalls[call]
				if !known {
					found = securitybindings.LibraryCall(call, context)
					libraryCalls[call] = found
				}
				return found
			},
		}
		return state
	})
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
	panic(fmt.Sprintf("secexposureunit: unexpected trace result %T", traced))
}

// report is `context.report` of createAnalyzer: details.taint (a trace result) becomes finding.trace; other details
// are copied onto the finding.
func report(context *rule.Context, node *ast.Node, ruleID string, message string, contextualReason string, details *rule.Object) {
	state := analysisStateOf(context)
	start := context.Start(node)
	key := jskit.NumberToString(float64(start)) + ":" + ruleID
	if state.reported[key] {
		return
	}
	state.reported[key] = true
	line, character := tsx.ECMALineAndCharacter(context.File, start)
	if !state.reviewCommentsKnown {
		state.hasReviewComments = reportcontext.HasReviewMarkers(context.Text)
		state.reviewCommentsKnown = true
	}
	reason := ""
	if state.hasReviewComments {
		reason = reportcontext.ReviewedReason(context, line, ruleID)
	}
	if reason == "" && state.models != nil {
		var trace *model.Trace
		if details != nil {
			if value, ok := details.Get("taint"); ok {
				trace, _ = value.(*model.Trace)
			}
		}
		// A declared function that covers the finding is named ahead of the rule's own context.
		reason, _ = DeclaredProtectionReason(state.models, ReportedFinding{
			Node: node, RuleId: ruleID, Trace: trace, Program: context.Program.TS, Taint: state.security.Taint,
		})
	}
	if reason == "" {
		reason = contextualReason
	}
	if reason == "" {
		if isMovedRule(ruleID) {
			// The moved rules keep the review reasons they had as performance rules (seed, benchmark and tooling sources).
			reason = reportcontext.RepeatedReviewContext(context, node, ruleID)
		} else {
			reason = state.security.FileContext.TestSourceReason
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

// isMovedRule is `movedRuleIds.has(ruleId)`.
func isMovedRule(ruleID string) bool {
	for _, movedRuleID := range coreproject.MovedRules() {
		if movedRuleID == ruleID {
			return true
		}
	}
	return false
}

// CreateAnalyzer is analyzeFile(program, sourceFile, policy) for the given modules; tests pass their own probe
// modules.
func CreateAnalyzer(modules []model.SecurityCheckModule) Analyzer {
	dispatch := checksByKind(modules)
	return func(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*LocatedFinding {
		ruleProgram := rule.ProgramOf(program)
		scan := ruleProgram.Scan
		if policy != scan.Policy {
			// The analyzer takes its own policy; the scan keeps everything else.
			scan = &rule.Scan{
				CurrentDirectory: scan.CurrentDirectory, FS: scan.FS, Policy: policy, ReviewFixes: scan.ReviewFixes,
				Snapshot: scan.Snapshot, SQLParser: scan.SQLParser, ReliabilityRules: scan.ReliabilityRules,
				OnlyUnits: scan.OnlyUnits, OnlyRules: scan.OnlyRules,
			}
		}
		context := rule.NewContext(scan, ruleProgram, sourceFile, "security")
		context.Reporter = report
		security := analysisStateOf(context).security
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			for _, check := range dispatch[node.Kind] {
				check(node, security)
			}
			tsx.ForEachChild(node, visit)
		}
		visit(sourceFile.AsNode())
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
		return findings
	}
}

// AnalyzeFile is createAnalyzer(registeredModules).
func AnalyzeFile(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*LocatedFinding {
	return CreateAnalyzer(registeredModules())(program, sourceFile, policy)
}

// checkTable is the `checks` object of an index.ts: the checks by syntax kind name, in the order the table lists them.
type checkTable struct {
	checks *jskit.Map[string, []model.SecurityCheck]
}

func newCheckTable() *checkTable {
	return &checkTable{checks: jskit.NewMap[string, []model.SecurityCheck]()}
}

// add lists checks under a syntax kind name.
func (table *checkTable) add(kindName string, checks ...model.SecurityCheck) {
	existing, _ := table.checks.Get(kindName)
	table.checks.Set(kindName, append(append([]model.SecurityCheck{}, existing...), checks...))
}

// addFrom lists `module.fn` for each module that holds its checks by syntax kind: the checks the module registered
// under the kind.
func (table *checkTable) addFrom(kindName string, modules ...*model.SecurityCheckModule) {
	for _, module := range modules {
		if module.Checks == nil {
			continue
		}
		checks, _ := module.Checks.Get(kindName)
		table.add(kindName, checks...)
	}
}

func (table *checkTable) module() model.SecurityCheckModule {
	return model.SecurityCheckModule{Checks: table.checks}
}

// registerCheck registers one check under the name lib/security/analyze.ts gives it: the module path below
// lib/security, `#`, and the function the module index registers. The analyzer hands the entry a plain *rule.Context;
// the context the check receives is rebuilt as createAnalyzer builds it.
// TODO(F-scan-program): drop this once the security analyzer passes a SecurityRuleContext (fileContext, libraryCall,
// taint) and installs the report function of this file (ProjectModels, DeclaredProtectionReason).
func registerCheck(hook rule.Hook, name string, check model.SecurityCheck, ruleIDs ...string) {
	rule.Register(rule.Entry{
		Hook:  hook,
		Name:  name,
		Unit:  unitID,
		Rules: ruleIDs,
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, analysisStateOf(context).security)
		},
	})
}
