package scopedrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-sec-scope-drizzle"

var securityContext = rule.NewKey[*model.SecurityRuleContext](unitID + ".context")
var programTaints = rule.NewKey[model.TaintApi](unitID + ".taint")

// lazyTaint is `get taint()` of the security rule context: createTaint(program) on first use.
// TODO(F-scan-program): with `security.models` declared the taint must be ObserveTaint(createTaint(program)).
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

// currentContext builds the per-file security context the way createSecurityRuleContext does in lib/security/analyze.ts:
// the file context is read once and the library-call lookups are memoized.
func currentContext(context *rule.Context) *model.SecurityRuleContext {
	if shared, linked := sec.SecurityContext(context); linked {
		return shared
	}
	return securityContext.InFile(context, func() *model.SecurityRuleContext {
		fileContext := seccore.CreateFileContext(context)
		libraryCalls := map[*ast.Node]*model.LibraryCall{}
		return &model.SecurityRuleContext{Context: context, Taint: lazyTaint{context: context}, FileContext: &model.FileContext{
			IsTestSource: fileContext.IsTestSource(), TestSourceReason: fileContext.TestSourceReason(),
			UnderNonProductionGuard: fileContext.UnderNonProductionGuard,
		}, LibraryCall: func(call *ast.Node) *model.LibraryCall {
			found, known := libraryCalls[call]
			if !known {
				found = securitybindings.LibraryCall(call, context)
				libraryCalls[call] = found
			}
			return found
		}}
	})
}

// entry registers one check of a policy module under the name the module index gives it in lib/security/analyze.ts.
func entry(hook rule.Hook, name string, ruleID string, check model.SecurityCheck) rule.Entry {
	return rule.Entry{
		Hook:  hook,
		Name:  name,
		Unit:  unitID,
		Rules: []string{ruleID},
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, currentContext(context))
		},
	}
}

func init() {
	rule.Register(
		entry(sec.HookCall, "scope/drizzle-policy#checkDrizzleScope", "drizzle-scope-unverified", checkDrizzleScope),
		entry(sec.HookCall, "scope/kysely-policy#check", "kysely-scope-unverified", kyselyPolicyCheck),
		entry(sec.HookCall, "scope/knex-policy#check", "knex-scope-unverified", knexPolicyCheck),
		entry(sec.HookCall, "scope/mikro-orm-policy#check", "mikro-orm-scope-unverified", mikroOrmPolicyCheck),
		entry(sec.HookCall, "scope/mongodb-policy#check", "mongodb-scope-unverified", mongodbPolicyCheck),
		entry(sec.HookCall, "injection/mysql-object-placeholder#check", mysqlObjectPlaceholderRuleId, mysqlObjectPlaceholderCheck),
		entry(sec.HookCall, "exposure/logging#check", "secret-in-log", loggingCheck),
		entry(sec.HookJsxAttribute, "exposure/jsx-url#checkJsxUrlAttribute", jsxUrlRuleId, checkJsxUrlAttribute),
	)
}
