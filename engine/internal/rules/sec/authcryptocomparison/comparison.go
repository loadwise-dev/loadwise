// Secrets compared with ===, which stops at the first differing character.
package authcryptocomparison

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

// A literal this short, such as the `'@me'` placeholder, is as easy to guess outright as to time.
const shortestTimedLiteral = 5

// isPublicMarker reports an operand whose type is one short string written in the source.
func isPublicMarker(node *ast.Node, typeChecker *checker.Checker) bool {
	nodeType := typeChecker.GetTypeAtLocation(ast.SkipOuterExpressions(node, ast.OEKAll))
	if nodeType.Flags()&checker.TypeFlagsStringLiteral == 0 {
		return false
	}
	value, isText := nodeType.AsLiteralType().Value().(string)
	return isText && len(value) < shortestTimedLiteral
}

// rewritesList reports a comparison that edits a list rather than admits a caller: a `filter` that drops
// the entries equal to the value, or a `map` that returns the value for an entry equal to it.
func rewritesList(comparison, secret, supplied *ast.Node, typeChecker *checker.Checker) bool {
	callback := coresyntaxast.EnclosingFunction(comparison)
	if callback == nil || len(callback.Parameters()) == 0 || !ast.IsIdentifier(callback.Parameters()[0].Name()) {
		return false
	}
	call := tsx.Parent(callback)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	entry := callback.Parameters()[0].Name()
	if !readsSame(supplied, entry, typeChecker) {
		return false
	}
	operator := comparison.AsBinaryExpression().OperatorToken.Kind
	differs := operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
	switch call.Expression().Name().Text() {
	case "filter":
		parent := tsx.Parent(comparison)
		return differs && (parent == callback || ast.IsReturnStatement(parent))
	case "map":
		branch := tsx.Parent(comparison)
		if differs || !ast.IsIfStatement(branch) {
			return false
		}
		statement := branch.AsIfStatement().ThenStatement
		if ast.IsBlock(statement) && len(tsx.Statements(statement)) == 1 {
			statement = tsx.Statements(statement)[0]
		}
		return ast.IsReturnStatement(statement) && statement.Expression() != nil &&
			ast.IsIdentifier(statement.Expression()) && readsSame(statement.Expression(), secret, typeChecker)
	}
	return false
}

// A comparison that decides acceptance never hands both values back. One whose every outcome returns the
// new value, and some outcome the stored one too, records a rotation instead.
func isReturnedEitherWay(comparison, secret, supplied *ast.Node, typeChecker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(supplied, ast.OEKAll)
	scope := coresyntaxast.EnclosingFunction(comparison)
	if scope == nil || !ast.IsIdentifier(value) || !ast.IsIfStatement(tsx.Parent(comparison)) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	returns, everyReturnHolds, keepsStored := 0, true, false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsReturnStatement(node) {
			returns++
			everyReturnHolds = everyReturnHolds && objectHolds(node.Expression(), symbol, typeChecker)
			keepsStored = keepsStored || node.Expression() != nil && readsSame(node.Expression(), secret, typeChecker)
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	tsx.ForEachChildUntil(scope.Body(), visit)
	return returns > 1 && everyReturnHolds && keepsStored
}

// readsSame reports an expression that reads the member or name `operand` reads.
func readsSame(expression, operand *ast.Node, typeChecker *checker.Checker) bool {
	base, path := memberPath(operand)
	symbol := typeChecker.GetSymbolAtLocation(base)
	if symbol == nil {
		return false
	}
	var reads func(node *ast.Node) bool
	reads = func(node *ast.Node) bool {
		if ast.IsPropertyAccessExpression(node) || ast.IsIdentifier(node) {
			if otherBase, otherPath := memberPath(node); otherPath == path && ast.IsIdentifier(otherBase) && typeChecker.GetSymbolAtLocation(otherBase) == symbol {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, reads)
	}
	return reads(expression)
}

// memberPath splits `stored?.secret` into its base and `.secret`.
func memberPath(node *ast.Node) (base *ast.Node, path string) {
	base = ast.SkipOuterExpressions(node, ast.OEKAll)
	for ast.IsPropertyAccessExpression(base) {
		path = "." + base.Name().Text() + path
		base = ast.SkipOuterExpressions(base.Expression(), ast.OEKAll)
	}
	return base, path
}

// objectHolds reports an object literal, or a choice between two, with a property whose value is symbol.
func objectHolds(expression *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if expression == nil || symbol == nil {
		return false
	}
	if ast.IsConditionalExpression(expression) {
		choice := expression.AsConditionalExpression()
		return objectHolds(choice.WhenTrue, symbol, typeChecker) && objectHolds(choice.WhenFalse, symbol, typeChecker)
	}
	if !ast.IsObjectLiteralExpression(expression) {
		return false
	}
	return slices.ContainsFunc(expression.Properties(), func(property *ast.Node) bool {
		if ast.IsShorthandPropertyAssignment(property) {
			return typeChecker.GetShorthandAssignmentValueSymbol(property) == symbol
		}
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		initializer := property.Initializer()
		return ast.IsIdentifier(initializer) && typeChecker.GetSymbolAtLocation(initializer) == symbol
	})
}

// TimingSafeProofPlan names `[timingSafeStringComparison]: comparison.getText()`, a symbol-keyed detail that never
// reaches the JSON report: the fix builder needs the compiler's proof for this exact comparison.
const TimingSafeProofPlan = "timingSafeStringComparison"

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
		if isFlagOperand(secret, context.File, context.Checker) || isFlagOperand(supplied, context.File, context.Checker) {
			return
		}
		if isPublicMarker(secret, context.Checker) || rewritesList(comparison, secret, supplied, context.Checker) ||
			isReturnedEitherWay(comparison, secret, supplied, context.Checker) || comesFromSameRequest(secret, supplied, context) {
			return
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
		reported := len(context.Findings())
		context.Report(
			comparison,
			"secret-compared-non-constant-time",
			message,
			reason,
			rule.NewObject().Set("taint", traced),
		)
		// The report may drop the finding, for a protection the project declares.
		if findings := context.Findings(); canFix && len(findings) > reported {
			findings[reported].SetPlan(TimingSafeProofPlan, context.NodeText(comparison))
		}
		return
	}
}
