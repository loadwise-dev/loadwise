package authcryptosecrets

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-sec-auth-crypto-secrets"

// Go-only: the TypeScript analyzer hands each rule a SecurityRuleContext; the Go analyzer hands the entries the plain
// *rule.Context. The members of the context the rules of this package read are rebuilt here, once per file.
// TODO(F-scan-program): drop this once the security analyzer passes a SecurityRuleContext (fileContext, libraryCall,
// taint). With `security.models` declared the taint must be ObserveTaint(createTaint(program)).

var securityContexts = rule.NewKey[*model.SecurityRuleContext]("authcryptosecrets.securityContext")
var programTaints = rule.NewKey[model.TaintApi]("authcryptosecrets.taint")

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
		fileContext := seccore.CreateFileContext(context)
		return &model.SecurityRuleContext{
			Context: context,
			FileContext: &model.FileContext{
				IsTestSource:            fileContext.IsTestSource(),
				TestSourceReason:        fileContext.TestSourceReason(),
				UnderNonProductionGuard: fileContext.UnderNonProductionGuard,
			},
			Taint: lazyTaint{context: context},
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
	const tlsRule = "tls-verification-disabled"
	const hardcodedSecretRule = "hardcoded-secret"
	rule.Register(
		entry(sec.HookSourceFile, "phase5-rules#checks.SourceFile", checkPhase5SourceFile, "server-action-missing-auth", "express-cookie-auth-missing-csrf"),
		entry(sec.HookCall, "auth-crypto/secrets#checkSigningKey", CheckSigningKey, hardcodedSecretRule),
		entry(sec.HookCall, "auth-crypto/signature-verification#checkDiscardedSignatureVerification", CheckDiscardedSignatureVerification, "discarded-signature-verification-result"),
		entry(sec.HookCall, "auth-crypto/weak-hash#checkWeakHash", CheckWeakHash, weakHashRuleID),
		entry(sec.HookCall, "auth-crypto/transport-and-ciphers#checkMysqlTls", CheckMysqlTls, tlsRule),
		entry(sec.HookCall, "phase5-rules#checks.CallExpression", checkPhase5Call, "ssrf-redirect-bypass", "vm-sandbox-escape", jwtWeakSecretRule, "graphql-batching-unbounded"),
		entry(sec.HookNew, "auth-crypto/transport-and-ciphers#checkTlsHostnameVerification", CheckTlsHostnameVerification, tlsRule),
		entry(sec.HookNew, "phase5-rules#checks.NewExpression", checkPhase5New, "vm-sandbox-escape", jwtWeakSecretRule, "graphql-batching-unbounded"),
		entry(sec.HookPropertyAssignment, "auth-crypto/transport-and-ciphers#checkTlsProperty", CheckTlsProperty, tlsRule),
		entry(sec.HookShorthandPropertyAssignment, "auth-crypto/transport-and-ciphers#checkTlsProperty", CheckTlsProperty, tlsRule),
		entry(sec.HookBinary, "auth-crypto/transport-and-ciphers#checkTlsAssignment", CheckTlsAssignment, tlsRule),
		entry(sec.HookStringLiteral, "auth-crypto/secrets#checkStringLiteral", CheckStringLiteral, hardcodedSecretRule),
		entry(sec.HookNoSubstitutionTemplate, "auth-crypto/secrets#checkStringLiteral", CheckStringLiteral, hardcodedSecretRule),
		entry(sec.HookTemplateHead, "auth-crypto/secrets#checkTemplateText", CheckTemplateText, hardcodedSecretRule),
		entry(sec.HookTemplateMiddle, "auth-crypto/secrets#checkTemplateText", CheckTemplateText, hardcodedSecretRule),
		entry(sec.HookTemplateTail, "auth-crypto/secrets#checkTemplateText", CheckTemplateText, hardcodedSecretRule),
	)
}
