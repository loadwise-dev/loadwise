package authcryptoplaintext

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-sec-auth-crypto-plaintext"

// Go-only: the TypeScript analyzer hands each rule a SecurityRuleContext; the Go analyzer hands the entries the plain
// *rule.Context. The members of the context the rules of this package read are rebuilt here, once per file.
// TODO(F-scan-program): drop this once the security analyzer passes a SecurityRuleContext (fileContext, libraryCall,
// taint). With `security.models` declared the taint must be ObserveTaint(createTaint(program)).

var securityContexts = rule.NewKey[*model.SecurityRuleContext]("authcryptoplaintext.securityContext")
var programTaints = rule.NewKey[model.TaintApi]("authcryptoplaintext.taint")

// lazyTaint is `get taint()` of the security rule context: createTaint(program) on first use.
type lazyTaint struct {
	context *rule.Context
}

func (lazy lazyTaint) api() model.TaintApi {
	return programTaints.InProgram(lazy.context.Program, func() model.TaintApi {
		return *taintcall.CreateTaint(lazy.context.Program.TS)
	})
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

// securityContextOf is the SecurityRuleContext of the file `context` runs on.
func securityContextOf(context *rule.Context) *model.SecurityRuleContext {
	if shared, linked := sec.SecurityContext(context); linked {
		return shared
	}
	return securityContexts.InFile(context, func() *model.SecurityRuleContext {
		libraryCalls := map[*ast.Node]*model.LibraryCall{}
		return &model.SecurityRuleContext{
			Context: context,
			Taint:   lazyTaint{context: context},
			LibraryCall: func(call *ast.Node) *model.LibraryCall {
				found, known := libraryCalls[call]
				if !known {
					found = securitybindings.LibraryCall(call, context)
					libraryCalls[call] = found
				}
				return found
			},
		}
	})
}

// entry registers one check under the name lib/security/analyze.ts gives it: the module path below lib/security, `#`,
// and the function the module index registers.
func entry(hook rule.Hook, name string, check model.SecurityCheck, ruleIDs ...string) rule.Entry {
	return rule.Entry{
		Hook:  hook,
		Name:  name,
		Unit:  unitID,
		Rules: ruleIDs,
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, securityContextOf(context))
		},
	}
}

func init() {
	const randomRule = "insecure-random-for-secret"
	rule.Register(
		entry(sec.HookCall, "request-forgery/upload-filename#checkDiskStorage", CheckDiskStorage, RuleId),
		entry(sec.HookCall, "auth-crypto/random#checkMathRandom", CheckMathRandom, randomRule),
		entry(sec.HookCall, "auth-crypto/random-libraries#checkPredictableIdLibrary", CheckPredictableIdLibrary, randomRule),
		entry(sec.HookCall, "auth-crypto/plaintext-password#checkPlaintextPassword", CheckPlaintextPassword, plaintextPasswordRuleId),
		entry(sec.HookCall, "auth-crypto/rate-limits#checkCall", RateLimitsCheckCall, rateLimitsRuleId),
		entry(sec.HookCall, "exposure/js-yaml#check", JsYamlCheck, jsYamlRuleId),
	)
}
