// Port of lib/security/auth-crypto/comparison.ts.
//
// Secrets compared with ===, which stops at the first differing character.
package authcryptocomparison

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

func isStrictComparison(kind ast.Kind) bool {
	return kind == ast.KindEqualsEqualsEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
}

func isComparisonOperator(kind ast.Kind) bool {
	return isStrictComparison(kind) ||
		kind == ast.KindEqualsEqualsToken ||
		kind == ast.KindExclamationEqualsToken
}

var secretName = jsre.MustCompile(`(?:signature|hmac|digest|secret|apiKey|api_key|token|otp|password|passwordHash|csrf)$`, "i")

const message = "This compares a secret with `===`, which stops at the first differing character and leaks timing. Compare with `crypto.timingSafeEqual` on equal-length buffers."

const bareTokenReason = "The compared value is a bare `token`, which may be an identifier rather than a secret."

func isStringOperand(node *ast.Node, typeChecker *checker.Checker) bool {
	nodeType := typeChecker.GetTypeAtLocation(node)
	alternatives := []*checker.Type{nodeType}
	if nodeType.IsUnion() && nodeType.Types() != nil {
		alternatives = nodeType.Types()
	}
	for _, alternative := range alternatives {
		if alternative.Flags()&checker.TypeFlagsStringLike == 0 {
			return false
		}
	}
	return true
}

// isUpperCaseStart is `/^[A-Z]/.test(text)`.
func isUpperCaseStart(text string) bool {
	return text != "" && text[0] >= 'A' && text[0] <= 'Z'
}

// `FieldType.SIGNATURE`: an enum or constant-table member is a label, whatever its name says.
func isConstantMember(expression *ast.Node) bool {
	return ast.IsPropertyAccessExpression(expression) &&
		ast.IsIdentifier(expression.Expression()) &&
		isUpperCaseStart(expression.Expression().Text()) &&
		isUpperCaseStart(expression.Name().Text())
}

func isConstantOperand(node *ast.Node) bool {
	expression := ast.SkipOuterExpressions(node, ast.OEKAll)
	return isConstantMember(expression) ||
		ast.IsStringLiteralLike(expression) ||
		ast.IsNumericLiteral(expression) ||
		ast.IsTypeOfExpression(expression) ||
		ast.IsVoidExpression(expression) ||
		(ast.IsIdentifier(expression) && expression.Text() == "undefined") ||
		expression.Kind == ast.KindNullKeyword ||
		expression.Kind == ast.KindTrueKeyword ||
		expression.Kind == ast.KindFalseKeyword
}

func hasSecretName(node *ast.Node) bool {
	name, ok := secexposure.LastSegment(node)
	return ok && secretName.Test(name)
}

// `createHmac(...).update(...).digest('hex')`, directly or through a const.
func isDigestOfHash(node *ast.Node, context *model.SecurityRuleContext) bool {
	current := secexposure.ResolveConstant(node, context.Checker, 0)
	if !ast.IsCallExpression(current) || !ast.IsPropertyAccessExpression(current.Expression()) {
		return false
	}
	if current.Expression().Name().Text() != "digest" {
		return false
	}
	for ast.IsCallExpression(current) {
		name, _ := secexposure.LibraryFunction(current, context, []string{"crypto"})
		if name == "createHmac" || name == "createHash" {
			return true
		}
		callee := ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		current = ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	}
	return false
}

func isUrlPasswordProperty(node *ast.Node, typeChecker *checker.Checker) bool {
	expression := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsPropertyAccessExpression(expression) || expression.Name().Text() != "password" {
		return false
	}
	symbol := typeChecker.GetTypeAtLocation(expression.Expression()).Symbol()
	return symbol != nil && symbol.Name == "URL"
}

// recordTimingSafeProof is `[timingSafeStringComparison]: comparison.getText()`: a symbol-keyed detail that never
// reaches the JSON report. The syntax-only fix builder in Node (site-fixes/secret-comparison.ts) needs the compiler's
// proof for this exact comparison.
func recordTimingSafeProof(context *model.SecurityRuleContext, comparison *ast.Node, comparisonText string) {
	// TODO(F-scan-program): Node must receive that this comparison carries the timing-safe proof (finding position and
	// text), since a symbol key cannot cross the JSON boundary.
}

func CheckSecretComparison(comparison *ast.Node, context *model.SecurityRuleContext) {
	binary := comparison.AsBinaryExpression()
	if !isComparisonOperator(binary.OperatorToken.Kind) {
		return
	}
	left, right := binary.Left, binary.Right
	if isConstantOperand(left) || isConstantOperand(right) {
		return
	}
	if isUrlPasswordProperty(left, context.Checker) || isUrlPasswordProperty(right, context.Checker) {
		return
	}
	candidates := [][2]*ast.Node{
		{left, right},
		{right, left},
	}
	for _, candidate := range candidates {
		secret, supplied := candidate[0], candidate[1]
		hashed := secexposure.FileMentions(context.File, []string{"crypto"}) && isDigestOfHash(secret, context)
		if !hashed && !hasSecretName(secret) {
			continue
		}
		traced := context.Taint.Trace(supplied, model.SinkKindSecretComparison, nil)
		if traced == nil || context.Taint.Trace(secret, model.SinkKindSecretComparison, nil) != nil {
			continue
		}
		segment, _ := secexposure.LastSegment(secret)
		ambiguous := !hashed && segment == "token"
		canFix := !ambiguous &&
			isStrictComparison(binary.OperatorToken.Kind) &&
			isStringOperand(left, context.Checker) &&
			isStringOperand(right, context.Checker)
		reason := ""
		if ambiguous {
			reason = bareTokenReason
		}
		if canFix {
			recordTimingSafeProof(context, comparison, context.NodeText(comparison))
		}
		context.Report(
			comparison,
			"secret-compared-non-constant-time",
			message,
			reason,
			rule.NewObject().Set("taint", traced),
		)
		return
	}
}
