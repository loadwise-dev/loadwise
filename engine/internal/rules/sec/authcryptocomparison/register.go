package authcryptocomparison

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-sec-auth-crypto-comparison"

// Go-only: the TypeScript analyzer hands each rule a SecurityRuleContext; the Go analyzer hands the entries the plain
// *rule.Context. The members of the context the rules of this package read are rebuilt here, once per file.
// TODO(F-scan-program): drop this once the security analyzer passes a SecurityRuleContext (fileContext, libraryCall,
// taint). With `security.models` declared the taint must be ObserveTaint(createTaint(program)).

var securityContexts = rule.NewKey[*model.SecurityRuleContext]("authcryptocomparison.securityContext")
var programTaints = rule.NewKey[model.TaintApi]("authcryptocomparison.taint")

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

// entry registers one check of the auth-crypto module under the name the module index gives it in
// lib/security/analyze.ts.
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
		entry(sec.HookCall, "auth-crypto/jwt#checkJwtDecode", CheckJwtDecode, "jwt-decode-for-auth"),
		entry(sec.HookCall, "auth-crypto/jwt#checkJwtVerify", CheckJwtVerify, "jwt-verify-without-algorithms"),
		entry(sec.HookCall, "auth-crypto/jwt#checkJwtSign", CheckJwtSign, "jwt-none-algorithm", "jwt-sign-without-expiry"),
		entry(sec.HookCall, "auth-crypto/jwt#checkUnsecuredJwt", CheckUnsecuredJwt, "jwt-none-algorithm"),
		entry(sec.HookCall, "auth-crypto/hashing#checkWeakPasswordHash", CheckWeakPasswordHash, "weak-password-hash"),
		entry(sec.HookCall, "auth-crypto/hashing#checkBcryptCost", CheckBcryptCost, "bcrypt-low-cost"),
		entry(sec.HookCall, "auth-crypto/hashing-parameters#checkWeakHashParameters", CheckWeakHashParameters, "weak-password-hash"),
		entry(sec.HookCall, "auth-crypto/node-ciphers#checkCipher", CheckCipher, "insecure-cipher"),
		entry(sec.HookCall, "auth-crypto/library-ciphers#checkLibraryCipher", CheckLibraryCipher, "insecure-cipher"),
		entry(sec.HookNew, "auth-crypto/jwt#checkJwtStrategy", CheckJwtStrategy, "jwt-verify-without-algorithms"),
		entry(sec.HookPropertyAssignment, "auth-crypto/jwt#checkJwtNone", CheckJwtNone, "jwt-none-algorithm"),
		entry(sec.HookShorthandPropertyAssignment, "auth-crypto/jwt#checkJwtNone", CheckJwtNone, "jwt-none-algorithm"),
		entry(sec.HookBinary, "auth-crypto/comparison#checkSecretComparison", CheckSecretComparison, "secret-compared-non-constant-time"),
	)
}
