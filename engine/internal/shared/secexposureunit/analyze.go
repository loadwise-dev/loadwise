// Port of lib/security/analyze.ts.
// Runs every registered security check over one source file: one full syntax walk, dispatched by
// node kind.
package secexposureunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptosecrets"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "O-sec-exposure"

// analysisState is what createAnalyzer's analyzeFile keeps for one file: the reported set, the review-comment answer,
// the project models and the rule context it hands the checks.
type analysisState struct {
	reported            map[string]bool
	hasReviewComments   bool
	reviewCommentsKnown bool
	models              *coreproject.ProjectModels
	security            *model.SecurityRuleContext
	taint               model.TaintApi
}

var analysisStates = rule.NewKey[*analysisState]("secexposureunit.analysis")

// lazyTaint is `get taint()` of the context: createTaint(program), built on first use because most files have no sink,
// then kept for the file. createTaint keeps one API per program, so every file and check shares its caches and limits.
type lazyTaint struct {
	context *rule.Context
	state   *analysisState
}

func (lazy lazyTaint) api() model.TaintApi {
	if lazy.state.taint == nil {
		lazy.state.taint = *taintcall.CreateTaint(lazy.context.Program.TS)
	}
	return lazy.state.taint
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
		var taint model.TaintApi = lazyTaint{context: context, state: state}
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

// SecurityContextOf is the `context` createAnalyzer's analyzeFile hands the checks of the file, built once per file.
func SecurityContextOf(context *rule.Context) *model.SecurityRuleContext {
	return analysisStateOf(context).security
}

// DeclaredProtectionReasonOf is the `models && declaredProtectionReason(models, { node, ruleId, trace, program,
// taint })` term of report: "" without `security.models` or a declaration that covers the finding.
func DeclaredProtectionReasonOf(context *rule.Context, node *ast.Node, ruleID string, details *rule.Object) string {
	state := analysisStateOf(context)
	if state.models == nil {
		return ""
	}
	var trace *model.Trace
	if details != nil {
		if value, ok := details.Get("taint"); ok {
			trace, _ = value.(*model.Trace)
		}
	}
	reason, _ := DeclaredProtectionReason(state.models, ReportedFinding{
		Node: node, RuleId: ruleID, Trace: trace, Program: context.Program.TS, Taint: state.security.Taint,
	})
	return reason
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
