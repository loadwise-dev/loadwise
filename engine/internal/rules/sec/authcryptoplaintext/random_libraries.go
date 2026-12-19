// Port of lib/security/auth-crypto/random-libraries.ts.
//
// Predictable id generators (`nanoid/non-secure`, shortid) whose output becomes a token or secret.
package authcryptoplaintext

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
)

const nonSecureNanoid = "nanoid/non-secure"

type predictableGeneratorKind string

const (
	generatorNone    predictableGeneratorKind = ""
	generatorNanoid  predictableGeneratorKind = "nanoid"
	generatorShortid predictableGeneratorKind = "shortid"
)

var predictableIdMessages = map[predictableGeneratorKind]string{
	generatorNanoid:  "`nanoid/non-secure` draws from `Math.random()`, so its ids are predictable and must not be tokens, codes or secrets. Import `nanoid` from `nanoid` instead.",
	generatorShortid: "shortid builds its ids from a timestamp and a counter with little randomness, so they are guessable and must not be tokens, codes or secrets. Use `crypto.randomBytes` or `nanoid`.",
}

// libraryMemberName is `info.method ?? info.exported`; ok is false for undefined.
func libraryMemberName(info *model.LibraryCall) (name string, ok bool) {
	if info.Method != nil {
		return *info.Method, true
	}
	if info.Exported != nil {
		return *info.Exported, true
	}
	return "", false
}

func isNonSecureCustomAlphabet(expression *ast.Node, context *model.SecurityRuleContext) bool {
	call := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return false
	}
	info := secexposure.LibraryInfo(call, context)
	if info == nil || info.Module == nil || *info.Module != nonSecureNanoid {
		return false
	}
	name, ok := libraryMemberName(info)
	return ok && name == "customAlphabet"
}

// bindingIs is `binding?.module === module && binding.exported === exported`.
func bindingIs(binding *model.ModuleBinding, module string, exported string) bool {
	return binding != nil && binding.Module == module && binding.Exported != nil && *binding.Exported == exported
}

// A variable holding a generator: `const makeCode = customAlphabet('0123456789', 6)` from
// nanoid/non-secure, `const makeId = nanoid` or `const generate = shortid.generate`.
func aliasedGenerator(callee *ast.Node, context *model.SecurityRuleContext) predictableGeneratorKind {
	value := secexposure.ResolveStable(callee, context, 0)
	if isNonSecureCustomAlphabet(value, context) {
		return generatorNanoid
	}
	if ast.IsIdentifier(value) {
		binding := securitybindings.ImportedFrom(value, context.Checker)
		if bindingIs(binding, nonSecureNanoid, "nanoid") {
			return generatorNanoid
		}
		if bindingIs(binding, "shortid", "generate") {
			return generatorShortid
		}
		return generatorNone
	}
	if !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "generate" {
		return generatorNone
	}
	binding := securitybindings.ImportedFrom(ast.SkipOuterExpressions(value.Expression(), ast.OEKAll), context.Checker)
	if bindingIs(binding, "shortid", "default") || bindingIs(binding, "shortid", "*") {
		return generatorShortid
	}
	return generatorNone
}

func predictableGenerator(call *ast.Node, context *model.SecurityRuleContext) predictableGeneratorKind {
	aliased := aliasedGenerator(ast.SkipOuterExpressions(call.Expression(), ast.OEKAll), context)
	if aliased != generatorNone {
		return aliased
	}
	info := secexposure.LibraryInfo(call, context)
	if info != nil && info.Module != nil && *info.Module == nonSecureNanoid {
		if name, ok := libraryMemberName(info); ok && name == "nanoid" {
			return generatorNanoid
		}
	}
	if info == nil || info.Module == nil || *info.Module != "shortid" {
		return generatorNone
	}
	name, _ := libraryMemberName(info)
	if name == "generate" || ((info.Method == nil || *info.Method == "") && (name == "default" || name == "*")) {
		return generatorShortid
	}
	return generatorNone
}

// The generators are meant for ids, so only a token, code or secret name reports.
func CheckPredictableIdLibrary(call *ast.Node, context *model.SecurityRuleContext) {
	if !secexposure.FileMentions(context.File, []string{nonSecureNanoid, "shortid"}) {
		return
	}
	generator := predictableGenerator(call, context)
	if generator == generatorNone {
		return
	}
	if includesSecret(landingNames(call, context, 0)) {
		context.Report(call, "insecure-random-for-secret", predictableIdMessages[generator], "", nil)
	}
}
