package queryloopsquery

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Retry and probe loops rarely run more than a handful of times; larger constants are treated as
// real scans.
const maxBoundedAttempts = 10
const maxLiteralIterations = 5

// An enum or literal union up to this size is a closed set of values, such as notification
// channels.
const maxLiteralDomain = 10

const literalFlags = checker.TypeFlagsStringLiteral | checker.TypeFlagsNumberLiteral | checker.TypeFlagsBooleanLiteral | checker.TypeFlagsEnumLiteral

var growingMethods = map[string]bool{"push": true, "unshift": true, "splice": true}
var objectReaders = map[string]bool{"keys": true, "values": true, "entries": true}

// constantNumber returns ok false where TypeScript returns undefined.
func constantNumber(expression *ast.Node, typeChecker *checker.Checker) (number float64, ok bool) {
	if expression == nil {
		return 0, false
	}
	value := skipOuterExpressions(expression)
	if ast.IsIdentifier(value) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || !hasNodeFlag(parentOf(declaration), ast.NodeFlagsConst) {
			return 0, false
		}
		value = nil
		if declaration.Initializer() != nil {
			value = skipOuterExpressions(declaration.Initializer())
		}
	}
	if value != nil && ast.IsNumericLiteral(value) {
		parsed, parsedOk := jskit.ToNumber(value.Text())
		if !parsedOk {
			return math.NaN(), true
		}
		return parsed, true
	}
	return 0, false
}

func isIncremented(counter *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	positiveStep := func(expression *ast.Node) bool {
		step, _ := constantNumber(expression, typeChecker)
		return step >= 1
	}
	increments := func(node *ast.Node) bool {
		if ast.IsPostfixUnaryExpression(node) &&
			node.AsPostfixUnaryExpression().Operator == ast.KindPlusPlusToken &&
			collections.SameBinding(node.AsPostfixUnaryExpression().Operand, counter, typeChecker) {
			return true
		}
		if ast.IsPrefixUnaryExpression(node) &&
			node.AsPrefixUnaryExpression().Operator == ast.KindPlusPlusToken &&
			collections.SameBinding(node.AsPrefixUnaryExpression().Operand, counter, typeChecker) {
			return true
		}
		if ast.IsBinaryExpression(node) && collections.SameBinding(node.AsBinaryExpression().Left, counter, typeChecker) {
			binary := node.AsBinaryExpression()
			if binary.OperatorToken.Kind == ast.KindPlusEqualsToken {
				return positiveStep(tsx.Unreparse(binary.Right))
			}
			if binary.OperatorToken.Kind == ast.KindEqualsToken &&
				ast.IsBinaryExpression(binary.Right) &&
				binary.Right.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken &&
				collections.SameBinding(binary.Right.AsBinaryExpression().Left, counter, typeChecker) &&
				positiveStep(tsx.Unreparse(binary.Right.AsBinaryExpression().Right)) {
				return true
			}
		}
		return false
	}
	var advancesOrExits func(node *ast.Node) bool
	advancesOrExits = func(node *ast.Node) bool {
		if ast.IsBlock(node) {
			statements := tsx.Statements(node)
			return len(statements) == 1 && advancesOrExits(statements[0])
		}
		if ast.IsExpressionStatement(node) {
			return increments(tsx.Unreparse(node.AsExpressionStatement().Expression))
		}
		return ast.IsBreakStatement(node) || ast.IsThrowStatement(node) || ast.IsReturnStatement(node)
	}
	if ast.IsForStatement(loop) && loop.AsForStatement().Incrementor != nil && increments(tsx.Unreparse(loop.AsForStatement().Incrementor)) {
		return true
	}
	if !ast.IsForStatement(loop) && !ast.IsWhileStatement(loop) && !ast.IsDoStatement(loop) {
		return false
	}
	body := loop.Statement()
	statements := []*ast.Node{body}
	if ast.IsBlock(body) {
		statements = tsx.Statements(body)
	}
	for _, statement := range statements {
		if ast.IsExpressionStatement(statement) && increments(tsx.Unreparse(statement.AsExpressionStatement().Expression)) {
			return true
		}
		if ast.IsIfStatement(statement) &&
			statement.AsIfStatement().ElseStatement != nil &&
			advancesOrExits(statement.AsIfStatement().ThenStatement) &&
			advancesOrExits(statement.AsIfStatement().ElseStatement) {
			return true
		}
		if containsContinue(statement) {
			return false
		}
	}
	return false
}

func containsContinue(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	return ast.IsContinueStatement(node) || tsx.ForEachChildUntil(node, containsContinue)
}

// `while (attempts < maxAttempts)` with an incremented counter and a small constant bound: a retry
// or probe loop.
func boundsCounter(condition *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(condition)
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	// Any conjunct that caps the counter caps the loop.
	if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		return boundsCounter(tsx.Unreparse(binary.Left), loop, typeChecker) || boundsCounter(tsx.Unreparse(binary.Right), loop, typeChecker)
	}
	inclusive := binary.OperatorToken.Kind == ast.KindLessThanEqualsToken
	if !ast.IsIdentifier(binary.Left) || (!inclusive && binary.OperatorToken.Kind != ast.KindLessThanToken) {
		return false
	}
	limit, hasLimit := constantNumber(tsx.Unreparse(binary.Right), typeChecker)
	inclusiveSlack := 0.0
	if inclusive {
		inclusiveSlack = 1
	}
	return hasLimit &&
		limit+inclusiveSlack <= maxBoundedAttempts &&
		isIncremented(binary.Left, loop, typeChecker)
}

func hasSmallConstantBound(loop model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsWhileStatement(loop) && !ast.IsDoStatement(loop) && !ast.IsForStatement(loop) {
		return false
	}
	var test *ast.Node
	switch {
	case ast.IsForStatement(loop):
		test = loop.AsForStatement().Condition
	case ast.IsWhileStatement(loop):
		test = loop.AsWhileStatement().Expression
	default:
		test = loop.AsDoStatement().Expression
	}
	return test != nil && boundsCounter(tsx.Unreparse(test), loop, typeChecker)
}

// A flatMap callback that returns a scalar or [] never yields more than one item per input.
func yieldsAtMostOne(result *ast.Node, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(result)
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return yieldsAtMostOne(tsx.Unreparse(conditional.WhenTrue), typeChecker) && yieldsAtMostOne(tsx.Unreparse(conditional.WhenFalse), typeChecker)
	}
	if ast.IsArrayLiteralExpression(value) {
		elements := value.AsArrayLiteralExpression().Elements.Nodes
		if len(elements) > 1 {
			return false
		}
		for _, element := range elements {
			if ast.IsSpreadElement(element) {
				return false
			}
		}
		return true
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	for _, member := range members {
		if symbol := member.Symbol(); symbol != nil && (symbol.Name == "Array" || symbol.Name == "ReadonlyArray") {
			return false
		}
	}
	return true
}

func flatMapKeepsSize(call *ast.Node, typeChecker *checker.Checker) bool {
	callback := astkit.Argument(call, 0)
	if callback == nil || !ast.IsArrowFunction(callback) {
		return false
	}
	if ast.IsBlock(callback.Body()) {
		return false
	}
	return yieldsAtMostOne(skipOuterExpressions(callback.Body()), typeChecker)
}

// queryLoopBoundsIteratedCollection finds the collection a repeat owner iterates, for the loop bounds.
func queryLoopBoundsIteratedCollection(owner model.RepeatOwner) *ast.Node {
	if ast.IsForOfStatement(owner) {
		return tsx.Unreparse(owner.AsForInOrOfStatement().Expression)
	}
	if !ast.IsFunctionLike(owner) {
		return nil
	}
	call := parentOf(sharedmisc.OutermostExpression(owner))
	if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(expressionOf(call)) {
		return collections.CallbackCollection(call)
	}
	return nil
}

// IsGrownLater reports whether the array grows after its declaration.
// A `const` array can still grow, and an empty literal is almost always an accumulator filled later.
func IsGrownLater(declaration *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsBlock(node) || ast.IsSourceFile(node) })
	if scope == nil {
		scope = declaration
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := skipOuterExpressions(expressionOf(node))
			if method, ok := coresyntaxast.StaticMemberName(callee); ok && growingMethods[method] &&
				collections.SameBinding(skipOuterExpressions(expressionOf(callee)), declaration.Name(), typeChecker) {
				return true
			}
		}
		if ast.IsBinaryExpression(node) &&
			ast.IsElementAccessExpression(node.AsBinaryExpression().Left) &&
			ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) &&
			collections.SameBinding(expressionOf(node.AsBinaryExpression().Left), declaration.Name(), typeChecker) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

// `Object.values(Status)` over an enum, or `Object.keys(LIMITS)` over a `const` object literal: a
// key set fixed in the source, no larger than a literal domain.
func readsFixedKeys(call *ast.Node, callee *ast.Node, typeChecker *checker.Checker) bool {
	receiver := skipOuterExpressions(expressionOf(callee))
	if !ast.IsIdentifier(receiver) ||
		receiver.Text() != "Object" ||
		!objectReaders[callee.Name().Text()] ||
		len(astkit.Arguments(call)) != 1 {
		return false
	}
	target := skipOuterExpressions(astkit.Arguments(call)[0])
	if !ast.IsIdentifier(target) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil {
		return false
	}
	if ast.IsEnumDeclaration(declaration) {
		return len(declaration.Members()) <= maxLiteralDomain
	}
	if !ast.IsVariableDeclaration(declaration) || !hasNodeFlag(parentOf(declaration), ast.NodeFlagsConst) {
		return false
	}
	var table *ast.Node
	if declaration.Initializer() != nil {
		table = skipOuterExpressions(declaration.Initializer())
	}
	if table == nil || !ast.IsObjectLiteralExpression(table) {
		return false
	}
	properties := table.AsObjectLiteralExpression().Properties.Nodes
	if len(properties) > maxLiteralDomain {
		return false
	}
	for _, property := range properties {
		if ast.IsSpreadAssignment(property) {
			return false
		}
	}
	return true
}

func isSmallLiteralCollection(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if expression == nil || depth > 6 {
		return false
	}
	value := skipOuterExpressions(expression)
	if ast.IsArrayLiteralExpression(value) {
		elements := value.AsArrayLiteralExpression().Elements.Nodes
		if len(elements) == 0 || len(elements) > maxLiteralIterations {
			return false
		}
		for _, element := range elements {
			if ast.IsSpreadElement(element) {
				return false
			}
		}
		return true
	}
	if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(expressionOf(value)) {
		callee := expressionOf(value)
		if readsFixedKeys(value, callee, typeChecker) {
			return true
		}
		// These array methods never return more items than the receiver holds.
		method := callee.Name().Text()
		return (method == "filter" || method == "slice" || method == "map" || (method == "flatMap" && flatMapKeepsSize(value, typeChecker))) &&
			collections.IsStandardArrayCall(value, typeChecker) &&
			isSmallLiteralCollection(expressionOf(callee), typeChecker, depth+1)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		hasNodeFlag(parentOf(declaration), ast.NodeFlagsConst) &&
		isSmallLiteralCollection(declaration.Initializer(), typeChecker, depth+1) &&
		!IsGrownLater(declaration, typeChecker)
}

func isConstantValue(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(expression)
	if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) {
		return true
	}
	return ast.IsPropertyAccessExpression(value) && typeChecker.GetTypeAtLocation(value).Flags()&literalFlags != 0
}

// `if (channel === Channel.Push) await query()` runs for one value of the loop item, not for every
// item.
func matchesOneItemValue(call model.QueryCall, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	binding := collections.ElementBinding(owner)
	if binding == nil || !ast.IsIdentifier(binding) {
		return false
	}
	var comparesItem func(condition *ast.Node) bool
	comparesItem = func(condition *ast.Node) bool {
		value := skipOuterExpressions(condition)
		if !ast.IsBinaryExpression(value) {
			return false
		}
		binary := value.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
			return comparesItem(tsx.Unreparse(binary.Left)) || comparesItem(tsx.Unreparse(binary.Right))
		}
		if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken && binary.OperatorToken.Kind != ast.KindEqualsEqualsToken {
			return false
		}
		pairs := [2][2]*ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}}
		for _, pair := range pairs {
			item, constant := pair[0], pair[1]
			if collections.SameBinding(item, binding, typeChecker) && isConstantValue(constant, typeChecker) {
				return true
			}
		}
		return false
	}
	for current := call; current != owner && parentOf(current) != nil; current = parentOf(current) {
		parent := parentOf(current)
		if ast.IsIfStatement(parent) &&
			parent.AsIfStatement().ThenStatement == current &&
			comparesItem(tsx.Unreparse(parent.AsIfStatement().Expression)) {
			return true
		}
	}
	return false
}

// Retry loops and fixed-size literal lists issue a bounded number of queries that batching cannot
// improve.
func isBoundedLoop(owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if collections.FindRepeatOwner(owner, typeChecker) != nil {
		return false
	}
	return hasSmallConstantBound(owner, typeChecker) || isSmallLiteralCollection(queryLoopBoundsIteratedCollection(owner), typeChecker, 0)
}
