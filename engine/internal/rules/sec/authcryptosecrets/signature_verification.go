// Port of lib/security/auth-crypto/signature-verification.ts.
package authcryptosecrets

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const synchronousVerifyArgumentCount = 4

func isNodeCryptoVerify(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsIdentifier(callee) {
		binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, &coresyntaxast.ImportBindingOptions{IncludeDefaultMembers: true})
		return binding != nil && binding.Module == "crypto" && binding.Exported != nil && *binding.Exported == "verify"
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "verify" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	binding := coresyntaxast.ResolveImportedBinding(receiver, typeChecker, nil)
	if binding == nil {
		binding = coresyntaxast.ResolveRequiredModule(receiver, typeChecker)
	}
	return binding != nil && binding.Module == "crypto" && binding.Exported != nil &&
		(*binding.Exported == "*" || *binding.Exported == "default")
}

// CheckDiscardedSignatureVerification is checkDiscardedSignatureVerification of signature-verification.ts. The call is
// a CallExpression.
func CheckDiscardedSignatureVerification(call *ast.Node, context *model.SecurityRuleContext) {
	arguments := tsx.Arguments(call)
	if len(arguments) != synchronousVerifyArgumentCount ||
		slices.ContainsFunc(arguments, ast.IsSpreadElement) ||
		!secexposure.FileMentions(context.File, []string{"crypto"}) {
		return
	}
	expression := call
	for tsx.Parent(expression) != nil && ast.IsOuterExpression(tsx.Parent(expression), ast.OEKAll) {
		expression = tsx.Parent(expression)
	}
	if !ast.IsExpressionStatement(tsx.Parent(expression)) || !isNodeCryptoVerify(call, context.Checker) {
		return
	}
	context.Report(
		call,
		"discarded-signature-verification-result",
		"The synchronous Node.js crypto.verify() result is ignored. Check the boolean or return it before trusting the signed data.",
		"",
		nil,
	)
}
