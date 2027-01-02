// Which predictable values are credentials beyond doubt: the name says so, the value is generated rather than picked
// from a list, and it is neither sample data nor the fallback of a secure generator.
package authcryptoplaintext

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// The credential must be what the name ends in: `passwordLength`, `otpInputName` and `couponDiscount` are not one.
	// `token`, `secret`, `nonce`, `session`, `coupon`, `verifier` and a bare `pin` also name parser tokens, throwaway
	// keys, offers, checkers and points on a map, so they report without confirming.
	unguessableName = jsre.MustCompile(`(?:^| )(?:otp|password|passwd|(?:otp|coupon) code|(?:code|pkce) verifier|api ?key|client secret|`+
		`(?:reset|invite|invitation|verification)(?: password)? (?:code|token)|(?:access|refresh|auth|csrf) token|pin code|`+
		`(?:reset|registration|login|user|account|security|access|card|verification) pin)(?: (?:code|value|string))?$`, "")

	sampleWord     = jsre.MustCompile(`(?:^| )(?:test|tests|mock|mocks|fake|dummy|demo|sample|samples|example|placeholder|stub|fixture|fixtures|seed|seeds|story)(?: |$)`, "")
	sampleDataText = jsre.MustCompile(`random|fake|dummy|mock|sample`, "i")
	secureRandom   = jsre.MustCompile(`\bcrypto\b|getRandomValues|randomBytes|randomUUID`, "i")
)

// unguessableDetails confirms a generated value when one of the names it lands in marks it as a credential.
func unguessableDetails(call *ast.Node, context *model.SecurityRuleContext) *rule.Object {
	for _, place := range landings(call, context, 0, false) {
		words := nameText(place.name)
		if !place.picked && classifyName(place.name) == nameClassSecret && unguessableName.Test(words) && !sampleWord.Test(words) &&
			!isSampleData(call) && !isSecureFallback(call) {
			return confirmation(ruleproof.GuessableCredential)
		}
	}
	return nil
}

// nameText is the words of a name in lower case: `passwordResetToken` is `password reset token`.
func nameText(name string) string {
	return strings.Join(secexposure.NameWords(name), " ")
}

// Sample data names its values after credentials without protecting anything with them: a function, class or variable
// named for it (`createMockUser`, `demoUser`), or a catalogue entry that says so (`{ description: "A random
// password.", getValue }`).
func isSampleData(node *ast.Node) bool {
	return ast.FindAncestor(node, func(ancestor *ast.Node) bool {
		if ast.IsObjectLiteralExpression(ancestor) {
			return slices.ContainsFunc(ancestor.Properties(), func(property *ast.Node) bool {
				return ast.IsPropertyAssignment(property) && ast.IsStringLiteralLike(property.Initializer()) &&
					sampleDataText.Test(property.Initializer().Text())
			})
		}
		if !ast.IsFunctionLike(ancestor) && !ast.IsClassLike(ancestor) && !ast.IsVariableDeclaration(ancestor) && !ast.IsPropertyAssignment(ancestor) {
			return false
		}
		name := ancestor.Name()
		return name != nil && ast.IsIdentifier(name) && sampleWord.Test(nameText(name.Text()))
	}) != nil
}

// isSecureFallback holds when the weak generator only runs where the secure one is missing: the other side of a
// condition, `??`, `catch`, or what follows `if (crypto) return ...`.
func isSecureFallback(call *ast.Node) bool {
	for current, parent := call, tsx.Parent(call); parent != nil && !ast.IsSourceFile(parent); current, parent = parent, tsx.Parent(parent) {
		switch {
		case ast.IsConditionalExpression(parent), ast.IsIfStatement(parent), ast.IsTryStatement(parent),
			ast.IsBinaryExpression(parent) && ast.IsLogicalOrCoalescingBinaryOperator(parent.AsBinaryExpression().OperatorToken.Kind):
			// The condition or the other branch; what runs next to the weak value says nothing about it.
			if tsx.ForEachChildUntil(parent, func(sibling *ast.Node) bool { return sibling != current && secureRandom.Test(nodeText(sibling)) }) {
				return true
			}
		case ast.IsBlock(parent):
			for _, statement := range parent.Statements() {
				if statement == current {
					break
				}
				if !ast.IsIfStatement(statement) && !ast.IsTryStatement(statement) {
					continue
				}
				if text := nodeText(statement); strings.Contains(text, "return") && secureRandom.Test(text) {
					return true
				}
			}
		}
	}
	return false
}
