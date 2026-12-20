package filesinjection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-sec-files-injection"

// Go-only: the TypeScript analyzer hands each rule a SecurityRuleContext; the Go analyzer hands the entries the plain
// *rule.Context. The members of the context the rules of this package read (taint, libraryCall) are rebuilt here, once
// per file. FileContext is not set: no rule of this unit reads it.
// TODO(F-scan-program): drop this once the security analyzer passes a SecurityRuleContext (fileContext, libraryCall,
// taint). With `security.models` declared the taint must be ObserveTaint(createTaint(program)).

var securityContexts = rule.NewKey[*model.SecurityRuleContext](unitID + ".securityContext")
var programTaints = rule.NewKey[model.TaintApi](unitID + ".taint")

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
	rule.Register(
		entry(sec.HookCall, "injection/ldap#check", LdapCheck, ldapRuleId),
		entry(sec.HookCall, "injection/command#check", CommandCheck, commandRuleId),
		entry(sec.HookCall, "injection/command#checkExecutable", CommandCheckExecutable, requestSelectedExecutableRuleId),
		entry(sec.HookCall, "injection/code#checkCode", CheckCode, codeInjectionRuleId),
		entry(sec.HookCall, "injection/code#checkDeserialization", CheckDeserialization, insecureDeserializationRuleId),
		entry(sec.HookCall, "injection/code#checkTemplate", CheckTemplate, templateInjectionRuleId),
		entry(sec.HookCall, "injection/escape-replace#checkEscapeReplace", CheckEscapeReplace, escapeReplaceRuleId),
		entry(sec.HookNew, "injection/code#checkCode", CheckCode, codeInjectionRuleId),
		entry(sec.HookTaggedTemplate, "injection/command-template#checkTemplate", CommandTemplateCheckTemplate, commandRuleId, requestSelectedExecutableRuleId),
	)
}
