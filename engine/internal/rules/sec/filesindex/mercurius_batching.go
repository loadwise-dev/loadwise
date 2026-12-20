// Port of lib/security/mercurius-batching.ts.
package filesindex

import (
	"math"
	"math/big"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// graphql-batching-unbounded for Mercurius: `app.register(mercurius, { allowBatchedQueries: true })`
// with no query depth, depth or cost validation rule, or persisted-query allowlist.

const mercuriusRuleID = "graphql-batching-unbounded"
const mercurius = "mercurius"
const maxResolutionDepth = 8
const mercuriusMessage = "Mercurius accepts batched queries without a `queryDepth`, a depth or cost validation rule, or a persisted-query allowlist, so one request can carry any number of expensive queries."

// literalKind tells which member of `string | number | bigint | boolean | null | undefined | typeof UNKNOWN_LITERAL`
// a literal holds.
type literalKind int

const (
	// unknownLiteral is UNKNOWN_LITERAL.
	unknownLiteral literalKind = iota
	undefinedLiteral
	nullLiteral
	booleanLiteral
	numberLiteral
	bigIntLiteral
	stringLiteral
)

// literal is the LiteralValue type of mercurius-batching.ts.
type literal struct {
	kind    literalKind
	boolean bool
	number  float64
	bigint  *big.Int
	text    string
}

// propertyResult is `Expression | 'unknown' | undefined`: node is nil for undefined; unknown is the string 'unknown'.
type propertyResult struct {
	node    *ast.Node
	unknown bool
}

// maybeBool is `boolean | undefined`.
type maybeBool int

const (
	undefinedBool maybeBool = iota
	falseBool
	trueBool
)

func boolOf(value bool) maybeBool {
	if value {
		return trueBool
	}
	return falseBool
}

// prototypeExpression returns nil where the TypeScript returns undefined.
func prototypeExpression(options *ast.Node) *ast.Node {
	properties := options.Properties()
	for position := len(properties) - 1; position >= 0; position-- {
		property := properties[position]
		if ast.IsPropertyAssignment(property) && !ast.IsComputedPropertyName(property.Name()) {
			if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && name == "__proto__" {
				return property.Initializer()
			}
		}
	}
	return nil
}

func propertyValue(options *ast.Node, name string, typeChecker *checker.Checker, depth int) propertyResult {
	property, unknown := coresyntaxast.EffectiveProperty(options, name, &coresyntaxast.EffectivePropertyOptions{
		GuardSpreadGetters: true,
		ResolveSpread: func(expression *ast.Node) *ast.Node {
			return sharedmisc.SingleUseConstValue(expression, typeChecker, nil)
		},
	}, 0)
	if unknown {
		return propertyResult{unknown: true}
	}
	if property != nil {
		if ast.IsSetAccessorDeclaration(property) {
			return propertyResult{}
		}
		if ast.IsPropertyAssignment(property) {
			return propertyResult{node: sharedmisc.UnwrapExpression(property.Initializer())}
		}
		if ast.IsShorthandPropertyAssignment(property) {
			return propertyResult{node: property.Name()}
		}
		return propertyResult{unknown: true}
	}
	protoExpression := prototypeExpression(options)
	if protoExpression == nil {
		return propertyResult{}
	}
	if literalValue(protoExpression, typeChecker, 0).kind != unknownLiteral {
		return propertyResult{}
	}
	var proto *ast.Node
	if depth < maxResolutionDepth {
		proto = sharedmisc.SingleUseConstValue(protoExpression, typeChecker, nil)
	}
	if proto == nil || !ast.IsObjectLiteralExpression(proto) {
		return propertyResult{unknown: true}
	}
	return propertyValue(proto, name, typeChecker, depth+1)
}

func resolveConstExpression(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	for depth := 0; depth < maxResolutionDepth && ast.IsIdentifier(value); depth++ {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil {
			break
		}
		value = initializer
	}
	return value
}

func numberLiteralOf(number float64) literal {
	return literal{kind: numberLiteral, number: number}
}

func specialNumberValue(value *ast.Node, typeChecker *checker.Checker) literal {
	if coresyntaxast.IsUnshadowedGlobal(value, "Infinity", typeChecker) {
		return numberLiteralOf(math.Inf(1))
	}
	if coresyntaxast.IsUnshadowedGlobal(value, "NaN", typeChecker) {
		return numberLiteralOf(math.NaN())
	}
	if ast.IsPropertyAccessExpression(value) &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression())), "Number", typeChecker) {
		switch value.Name().Text() {
		case "POSITIVE_INFINITY":
			return numberLiteralOf(math.Inf(1))
		case "NEGATIVE_INFINITY":
			return numberLiteralOf(math.Inf(-1))
		case "NaN":
			return numberLiteralOf(math.NaN())
		}
	}
	return literal{kind: unknownLiteral}
}

func prefixLiteralValue(value *ast.Node, typeChecker *checker.Checker, depth int) literal {
	if !ast.IsPrefixUnaryExpression(value) {
		return literal{kind: unknownLiteral}
	}
	prefix := value.AsPrefixUnaryExpression()
	numeric := literalValue(prefix.Operand, typeChecker, depth+1)
	if prefix.Operator == ast.KindPlusToken && numeric.kind == numberLiteral {
		return numeric
	}
	if prefix.Operator == ast.KindMinusToken && numeric.kind == numberLiteral {
		return numberLiteralOf(-numeric.number)
	}
	if prefix.Operator == ast.KindMinusToken && numeric.kind == bigIntLiteral {
		return literal{kind: bigIntLiteral, bigint: new(big.Int).Neg(numeric.bigint)}
	}
	return literal{kind: unknownLiteral}
}

func literalValue(expression *ast.Node, typeChecker *checker.Checker, depth int) literal {
	if depth >= maxResolutionDepth {
		return literal{kind: unknownLiteral}
	}
	value := resolveConstExpression(expression, typeChecker)
	if ast.IsStringLiteralLike(value) {
		return literal{kind: stringLiteral, text: value.Text()}
	}
	if ast.IsNumericLiteral(value) {
		number, ok := jskit.ToNumber(strings.ReplaceAll(value.Text(), "_", ""))
		if !ok {
			number = math.NaN()
		}
		return numberLiteralOf(number)
	}
	if ast.IsBigIntLiteral(value) {
		key, ok := coresyntaxast.LiteralKey(value)
		if !ok {
			return literal{kind: unknownLiteral}
		}
		parsed, _ := new(big.Int).SetString(key, 10)
		return literal{kind: bigIntLiteral, bigint: parsed}
	}
	if ast.IsPrefixUnaryExpression(value) {
		return prefixLiteralValue(value, typeChecker, depth)
	}
	if value.Kind == ast.KindTrueKeyword {
		return literal{kind: booleanLiteral, boolean: true}
	}
	if value.Kind == ast.KindFalseKeyword {
		return literal{kind: booleanLiteral}
	}
	if value.Kind == ast.KindNullKeyword {
		return literal{kind: nullLiteral}
	}
	if ast.IsVoidExpression(value) || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return literal{kind: undefinedLiteral}
	}
	return specialNumberValue(value, typeChecker)
}

// orderedLiteral turns a literal into the string, number or bigint the relational operators compare.
func orderedLiteral(value literal) literal {
	switch value.kind {
	case undefinedLiteral:
		return numberLiteralOf(math.NaN())
	case nullLiteral:
		return numberLiteralOf(0)
	case booleanLiteral:
		if value.boolean {
			return numberLiteralOf(1)
		}
		return numberLiteralOf(0)
	}
	return value
}

// stringToNumber is Number(text) for a string.
func stringToNumber(text string) float64 {
	number, ok := jskit.ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return number
}

// stringToBigInt is StringToBigInt of the ECMAScript specification; the second result is false for undefined.
func stringToBigInt(text string) (*big.Int, bool) {
	trimmed := jskit.Trim(text)
	if trimmed == "" {
		return new(big.Int), true
	}
	base := 10
	digits := trimmed
	if len(trimmed) > 2 && trimmed[0] == '0' {
		switch trimmed[1] {
		case 'x', 'X':
			base, digits = 16, trimmed[2:]
		case 'o', 'O':
			base, digits = 8, trimmed[2:]
		case 'b', 'B':
			base, digits = 2, trimmed[2:]
		}
	}
	if base != 10 && strings.ContainsAny(digits, "+-_") {
		return nil, false
	}
	if strings.Contains(digits, "_") {
		return nil, false
	}
	parsed, ok := new(big.Int).SetString(digits, base)
	return parsed, ok
}

// compareBigIntNumber orders a bigint and a number mathematically; the second result is false when the number is NaN.
func compareBigIntNumber(integer *big.Int, number float64) (int, bool) {
	if math.IsNaN(number) {
		return 0, false
	}
	return new(big.Float).SetInt(integer).Cmp(big.NewFloat(number)), true
}

// strictEquals is `left === right` for two primitive literals.
func strictEquals(left literal, right literal) bool {
	if left.kind != right.kind {
		return false
	}
	switch left.kind {
	case booleanLiteral:
		return left.boolean == right.boolean
	case numberLiteral:
		return left.number == right.number
	case bigIntLiteral:
		return left.bigint.Cmp(right.bigint) == 0
	case stringLiteral:
		return left.text == right.text
	}
	return true
}

// looseEquals is `left == right` for two primitive literals.
func looseEquals(left literal, right literal) bool {
	if left.kind == right.kind {
		return strictEquals(left, right)
	}
	leftNullish := left.kind == undefinedLiteral || left.kind == nullLiteral
	rightNullish := right.kind == undefinedLiteral || right.kind == nullLiteral
	if leftNullish || rightNullish {
		return leftNullish && rightNullish
	}
	if left.kind == booleanLiteral {
		return looseEquals(orderedLiteral(left), right)
	}
	if right.kind == booleanLiteral {
		return looseEquals(left, orderedLiteral(right))
	}
	switch {
	case left.kind == numberLiteral && right.kind == stringLiteral:
		return left.number == stringToNumber(right.text)
	case left.kind == stringLiteral && right.kind == numberLiteral:
		return stringToNumber(left.text) == right.number
	case left.kind == bigIntLiteral && right.kind == stringLiteral:
		parsed, ok := stringToBigInt(right.text)
		return ok && left.bigint.Cmp(parsed) == 0
	case left.kind == stringLiteral && right.kind == bigIntLiteral:
		parsed, ok := stringToBigInt(left.text)
		return ok && right.bigint.Cmp(parsed) == 0
	case left.kind == bigIntLiteral && right.kind == numberLiteral:
		order, ok := compareBigIntNumber(left.bigint, right.number)
		return ok && order == 0
	case left.kind == numberLiteral && right.kind == bigIntLiteral:
		order, ok := compareBigIntNumber(right.bigint, left.number)
		return ok && order == 0
	}
	return false
}

// lessThan is the abstract relational comparison `left < right` of two string, number or bigint literals; the second
// result is false where the comparison is undefined.
func lessThan(left literal, right literal) (bool, bool) {
	switch {
	case left.kind == stringLiteral && right.kind == stringLiteral:
		return jskit.CompareStrings(left.text, right.text) < 0, true
	case left.kind == bigIntLiteral && right.kind == stringLiteral:
		parsed, ok := stringToBigInt(right.text)
		return ok && left.bigint.Cmp(parsed) < 0, ok
	case left.kind == stringLiteral && right.kind == bigIntLiteral:
		parsed, ok := stringToBigInt(left.text)
		return ok && parsed.Cmp(right.bigint) < 0, ok
	case left.kind == bigIntLiteral && right.kind == bigIntLiteral:
		return left.bigint.Cmp(right.bigint) < 0, true
	case left.kind == bigIntLiteral:
		order, ok := compareBigIntNumber(left.bigint, numberOfOrdered(right))
		return ok && order < 0, ok
	case right.kind == bigIntLiteral:
		order, ok := compareBigIntNumber(right.bigint, numberOfOrdered(left))
		return ok && order > 0, ok
	}
	leftNumber, rightNumber := numberOfOrdered(left), numberOfOrdered(right)
	if math.IsNaN(leftNumber) || math.IsNaN(rightNumber) {
		return false, false
	}
	return leftNumber < rightNumber, true
}

// numberOfOrdered is ToNumber of a string or number literal.
func numberOfOrdered(value literal) float64 {
	if value.kind == stringLiteral {
		return stringToNumber(value.text)
	}
	return value.number
}

func comparisonValue(expression *ast.Node, typeChecker *checker.Checker) maybeBool {
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	switch operator {
	case ast.KindLessThanToken, ast.KindGreaterThanToken, ast.KindLessThanEqualsToken, ast.KindGreaterThanEqualsToken,
		ast.KindEqualsEqualsToken, ast.KindExclamationEqualsToken, ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken:
	default:
		return undefinedBool
	}
	left := literalValue(binary.Left, typeChecker, 0)
	right := literalValue(binary.Right, typeChecker, 0)
	if left.kind == unknownLiteral || right.kind == unknownLiteral {
		return undefinedBool
	}
	if operator == ast.KindEqualsEqualsEqualsToken {
		return boolOf(strictEquals(left, right))
	}
	if operator == ast.KindExclamationEqualsEqualsToken {
		return boolOf(!strictEquals(left, right))
	}
	if operator == ast.KindEqualsEqualsToken || operator == ast.KindExclamationEqualsToken {
		// Both operands are proven primitive literals. Apply the coercion of the analyzed operator.
		coercedEqual := looseEquals(left, right)
		if operator == ast.KindEqualsEqualsToken {
			return boolOf(coercedEqual)
		}
		return boolOf(!coercedEqual)
	}
	orderedLeft := orderedLiteral(left)
	orderedRight := orderedLiteral(right)
	switch operator {
	case ast.KindLessThanToken:
		result, defined := lessThan(orderedLeft, orderedRight)
		return boolOf(defined && result)
	case ast.KindLessThanEqualsToken:
		result, defined := lessThan(orderedRight, orderedLeft)
		return boolOf(defined && !result)
	case ast.KindGreaterThanToken:
		result, defined := lessThan(orderedRight, orderedLeft)
		return boolOf(defined && result)
	case ast.KindGreaterThanEqualsToken:
		result, defined := lessThan(orderedLeft, orderedRight)
		return boolOf(defined && !result)
	}
	return undefinedBool
}

func logicalValue(expression *ast.Node, typeChecker *checker.Checker, depth int) maybeBool {
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator != ast.KindAmpersandAmpersandToken && operator != ast.KindBarBarToken {
		return undefinedBool
	}
	shortCircuit := boolOf(operator == ast.KindBarBarToken)
	left := flagValue(binary.Left, typeChecker, depth)
	if left == shortCircuit {
		return shortCircuit
	}
	right := flagValue(binary.Right, typeChecker, depth)
	// An unknown left value only collapses when both possible paths agree.
	if left == undefinedBool && right != shortCircuit {
		return undefinedBool
	}
	return right
}

func flagValue(expression *ast.Node, typeChecker *checker.Checker, depth int) maybeBool {
	current := sharedmisc.UnwrapExpression(expression)
	if coresyntaxast.StaticFalsy(current, typeChecker) {
		return falseBool
	}
	if coresyntaxast.StaticTruthy(current, typeChecker) {
		return trueBool
	}
	if depth >= maxResolutionDepth {
		return undefinedBool
	}
	nextDepth := depth + 1
	if ast.IsIdentifier(current) {
		if initializer := sharedmisc.ConstInitializer(current, typeChecker); initializer != nil {
			return flagValue(initializer, typeChecker, nextDepth)
		}
	} else if ast.IsPrefixUnaryExpression(current) && current.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand := flagValue(current.AsPrefixUnaryExpression().Operand, typeChecker, nextDepth)
		if operand == undefinedBool {
			return undefinedBool
		}
		return boolOf(operand == falseBool)
	} else if ast.IsBinaryExpression(current) {
		if logical := logicalValue(current, typeChecker, nextDepth); logical != undefinedBool {
			return logical
		}
		return comparisonValue(current, typeChecker)
	} else if ast.IsConditionalExpression(current) {
		conditional := current.AsConditionalExpression()
		condition := flagValue(conditional.Condition, typeChecker, nextDepth)
		if condition != undefinedBool {
			if condition == trueBool {
				return flagValue(conditional.WhenTrue, typeChecker, nextDepth)
			}
			return flagValue(conditional.WhenFalse, typeChecker, nextDepth)
		}
		yes := flagValue(conditional.WhenTrue, typeChecker, nextDepth)
		if yes == flagValue(conditional.WhenFalse, typeChecker, nextDepth) {
			return yes
		}
	}
	value := literalValue(current, typeChecker, depth)
	if value.kind != unknownLiteral {
		return boolOf(literalTruthy(value))
	}
	return undefinedBool
}

// literalTruthy is `Boolean(literal)`.
func literalTruthy(value literal) bool {
	switch value.kind {
	case booleanLiteral:
		return value.boolean
	case numberLiteral:
		return value.number != 0 && !math.IsNaN(value.number)
	case bigIntLiteral:
		return value.bigint.Sign() != 0
	case stringLiteral:
		return value.text != ""
	}
	return false
}

func hasNullishValue(expression *ast.Node, typeChecker *checker.Checker) bool {
	return coresyntaxast.StaticNullish(resolveConstExpression(expression, typeChecker), typeChecker)
}

func localValidationRule(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := resolveConstExpression(expression, typeChecker)
	if !ast.IsIdentifier(value) {
		return value
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	file := ast.GetSourceFileOfNode(value)
	if declaration == nil ||
		!ast.IsFunctionDeclaration(declaration) ||
		declaration.Body() == nil ||
		ast.GetSourceFileOfNode(declaration) != file {
		return value
	}
	references, _ := sharedmisc.IdentifiersByName(file.AsNode()).Get(value.Text())
	for _, reference := range references {
		symbol := typeChecker.GetSymbolAtLocation(reference)
		if symbol != nil && symbol.ValueDeclaration == declaration && ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference)) {
			return value
		}
	}
	return declaration
}

func hasDepthLimit(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := literalValue(expression, typeChecker, 0)
	if value.kind == unknownLiteral {
		return true
	}
	return value.kind == numberLiteral && !math.IsInf(value.number, 0) && !math.IsNaN(value.number) && value.number > 0
}

// The value of a getter is the callback GraphQL invokes, so follow the callbacks it returns. The
// getter body runs when GraphQL reads the property, so a call it executes can apply the limit and
// therefore stays opaque, just like a call in a validation function body.
func accessorMayLimit(accessor *ast.Node, context *model.SecurityRuleContext, seen *jskit.Set[*ast.Node]) bool {
	var visit func(current *ast.Node) bool
	visit = func(current *ast.Node) bool {
		if current != accessor && ast.IsFunctionLike(current) {
			return false
		}
		if ast.IsReturnStatement(current) &&
			current.Expression() != nil &&
			callbackMayLimit(current.Expression(), context, seen) {
			return true
		}
		if ast.IsCallExpression(current) || ast.IsNewExpression(current) {
			callee := localValidationRule(tsx.Unreparse(current.Expression()), context.Checker)
			if !ast.IsFunctionLike(callee) || functionMayLimit(callee, context, seen) {
				return true
			}
		}
		return tsx.ForEachChildUntil(current, visit)
	}
	return visit(accessor)
}

// GraphQL invokes only the PascalCase node-kind and Enter/Leave callbacks of the visitor a validation
// rule returns, including a node-kind object, a method, the value of an accessor, or a spread of a
// readable visitor. A computed key read from a local constant or literal is the key GraphQL sees; a
// key this rule cannot resolve may still name an invoked callback, so its callback is read and stays
// opaque when unreadable. A returned callback this rule cannot read may install the limit, so it stays
// opaque, while a local callback is followed. An empty visitor, a message and other data stay inert,
// so their registration is still reported. The second result is false where the TypeScript returns undefined.
func visitorPropertyName(property *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if ast.IsSpreadAssignment(property) {
		return "", false
	}
	if !ast.IsComputedPropertyName(property.Name()) {
		return coresyntaxast.StaticPropertyName(property.Name(), nil)
	}
	key := literalValue(property.Name().Expression(), typeChecker, 0)
	switch key.kind {
	case stringLiteral:
		return key.text, true
	case numberLiteral:
		return jskit.NumberToString(key.number), true
	case bigIntLiteral:
		return key.bigint.String(), true
	}
	return coresyntaxast.StaticPropertyName(property.Name(), nil)
}

func visitorPropertyMayLimit(property *ast.Node, context *model.SecurityRuleContext, seen *jskit.Set[*ast.Node]) bool {
	if ast.IsSpreadAssignment(property) {
		spread := sharedmisc.SingleUseConstValue(property.Expression(), context.Checker, nil)
		return spread == nil || !ast.IsObjectLiteralExpression(spread) || returnedVisitorMayLimit(spread, context, seen)
	}
	name, hasName := visitorPropertyName(property, context.Checker)
	if hasName && name != "enter" && name != "leave" && !(name != "" && name[0] >= 'A' && name[0] <= 'Z') {
		return false
	}
	if ast.IsGetAccessorDeclaration(property) {
		return accessorMayLimit(property, context, seen)
	}
	if ast.IsMethodDeclaration(property) {
		return functionMayLimit(property, context, seen)
	}
	var callback *ast.Node
	if ast.IsPropertyAssignment(property) {
		callback = property.Initializer()
	} else if ast.IsShorthandPropertyAssignment(property) {
		callback = property.Name()
	}
	return callback != nil && callbackMayLimit(callback, context, seen)
}

func returnedVisitorMayLimit(expression *ast.Node, context *model.SecurityRuleContext, seen *jskit.Set[*ast.Node]) bool {
	value := resolveConstExpression(expression, context.Checker)
	if !ast.IsObjectLiteralExpression(value) || seen.Has(value) {
		return false
	}
	seen.Add(value)
	for _, property := range value.Properties() {
		if visitorPropertyMayLimit(property, context, seen) {
			return true
		}
	}
	return false
}

func callbackMayLimit(expression *ast.Node, context *model.SecurityRuleContext, seen *jskit.Set[*ast.Node]) bool {
	value := resolveConstExpression(expression, context.Checker)
	if ast.IsFunctionLike(value) {
		return functionMayLimit(value, context, seen)
	}
	if ast.IsObjectLiteralExpression(value) {
		return returnedVisitorMayLimit(value, context, seen)
	}
	if ast.IsIdentifier(value) {
		localRule := localValidationRule(value, context.Checker)
		if ast.IsFunctionLike(localRule) {
			return functionMayLimit(localRule, context, seen)
		}
		return true
	}
	return ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)
}

// A validation function that installs a limit calls a depth, complexity or cost rule, a local helper
// it invokes that does, or returns a visitor callback it cannot read. A term in a comment, a message or
// a bare reference returned where GraphQL expects a visitor proves nothing, so it is not a limit. A call
// this rule cannot resolve stays opaque, since it may install the limit itself. A nested helper the
// function never calls cannot apply a limit, so its body is not inspected. A nil seen is the TypeScript default
// `new Set<Node>()`.
func functionMayLimit(node *ast.Node, context *model.SecurityRuleContext, seen *jskit.Set[*ast.Node]) bool {
	if seen == nil {
		seen = jskit.NewSet[*ast.Node]()
	}
	if seen.Has(node) {
		return false
	}
	seen.Add(node)
	var visit func(current *ast.Node) bool
	visit = func(current *ast.Node) bool {
		if current != node && ast.IsFunctionLike(current) {
			return false
		}
		if ast.IsReturnStatement(current) && current.Expression() != nil {
			if returnedVisitorMayLimit(current.Expression(), context, seen) {
				return true
			}
		}
		if ast.IsArrowFunction(current) && !ast.IsBlock(current.Body()) {
			if returnedVisitorMayLimit(current.Body(), context, seen) {
				return true
			}
		}
		if ast.IsCallExpression(current) || ast.IsNewExpression(current) {
			callee := localValidationRule(tsx.Unreparse(current.Expression()), context.Checker)
			if !ast.IsFunctionLike(callee) || functionMayLimit(callee, context, seen) {
				return true
			}
		}
		return tsx.ForEachChildUntil(current, visit)
	}
	return visit(node)
}

func validationMayLimit(array *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	for _, element := range array.Elements() {
		if ast.IsSpreadElement(element) {
			spread := sharedmisc.SingleUseConstValue(element.Expression(), context.Checker, nil)
			if depth >= maxResolutionDepth || spread == nil || !ast.IsArrayLiteralExpression(spread) {
				return true
			}
			if validationMayLimit(spread, context, depth+1) {
				return true
			}
			continue
		}
		localRule := localValidationRule(element, context.Checker)
		if !ast.IsFunctionLike(localRule) || functionMayLimit(localRule, context, nil) {
			return true
		}
	}
	return false
}

// A depth limit, persisted queries only, or validation rules that apply a depth, complexity or cost
// rule. Leave unreadable limits and rules alone.
func hasLimit(options *ast.Node, context *model.SecurityRuleContext) bool {
	depth := propertyValue(options, "queryDepth", context.Checker, 0)
	if depth.unknown || (depth.node != nil && hasDepthLimit(depth.node, context.Checker)) {
		return true
	}
	persisted := propertyValue(options, "onlyPersisted", context.Checker, 0)
	if persisted.unknown || (persisted.node != nil && flagValue(persisted.node, context.Checker, 0) != falseBool) {
		return true
	}
	rules := propertyValue(options, "validationRules", context.Checker, 0)
	if rules.unknown {
		return true
	}
	if rules.node == nil || hasNullishValue(rules.node, context.Checker) {
		return false
	}
	array := sharedmisc.SingleUseConstValue(rules.node, context.Checker, nil)
	if array == nil || !ast.IsArrayLiteralExpression(array) {
		return true
	}
	return validationMayLimit(array, context, 0)
}

// `mercurius` imported or required, or `require('mercurius')` inline.
func isMercurius(plugin *ast.Node, context *model.SecurityRuleContext) bool {
	value := sharedmisc.UnwrapExpression(plugin)
	binding := coresyntaxast.ResolveImportedBinding(value, context.Checker, nil)
	if binding == nil {
		binding = coresyntaxast.ResolveRequiredModule(value, context.Checker)
	}
	return binding != nil && binding.Module == mercurius
}

// CheckMercuriusBatching is checkMercuriusBatching of mercurius-batching.ts. The node is a CallExpression.
func CheckMercuriusBatching(call *ast.Node, context *model.SecurityRuleContext) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "register" {
		return
	}
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || !isMercurius(arguments[0], context) {
		return
	}
	options := sharedmisc.SingleUseConstValue(arguments[1], context.Checker, nil)
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return
	}
	for _, property := range options.Properties() {
		if ast.IsGetAccessorDeclaration(property) {
			return
		}
	}
	batching := propertyValue(options, "allowBatchedQueries", context.Checker, 0)
	if batching.node == nil ||
		batching.unknown ||
		flagValue(batching.node, context.Checker, 0) != trueBool ||
		hasLimit(options, context) {
		return
	}
	context.Report(call, mercuriusRuleID, mercuriusMessage, "", nil)
}
