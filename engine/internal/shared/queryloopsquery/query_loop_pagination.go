// Port of lib/performance/query-loops/query-loop-pagination.ts.
package queryloopsquery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isPageScan(loop *ast.Node) bool {
	return (ast.IsWhileStatement(loop) && loop.AsWhileStatement().Expression.Kind == ast.KindTrueKeyword) ||
		(ast.IsForStatement(loop) &&
			loop.AsForStatement().Initializer == nil &&
			loop.AsForStatement().Condition == nil &&
			loop.AsForStatement().Incrementor == nil)
}

// A short final page ends this scan. The rows used for a set query must be the same collection.
func hasShortPageExit(rows *ast.Node, owner model.PageScan, typeChecker *checker.Checker) bool {
	if !ast.IsBlock(owner.Statement()) {
		return false
	}
	for _, statement := range tsx.Statements(owner.Statement()) {
		if !ast.IsIfStatement(statement) || !exitsLoop(statement.AsIfStatement().ThenStatement, owner) {
			continue
		}
		condition := skipOuterExpressions(tsx.Unreparse(statement.AsIfStatement().Expression))
		if !ast.IsBinaryExpression(condition) {
			continue
		}
		binary := condition.AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindLessThanToken ||
			!ast.IsPropertyAccessExpression(binary.Left) ||
			binary.Left.Name().Text() != "length" ||
			!collections.SameBinding(expressionOf(binary.Left), rows, typeChecker) {
			continue
		}
		if _, hasBatchSize := collections.FixedBatchSize(tsx.Unreparse(binary.Right), typeChecker); hasBatchSize {
			return true
		}
	}
	return false
}

// isOneLiteral is `ts.isNumericLiteral(node) && Number(node.text) === 1`.
func isOneLiteral(node *ast.Node) bool {
	if !ast.IsNumericLiteral(node) {
		return false
	}
	parsed, ok := jskit.ToNumber(node.Text())
	return ok && parsed == 1
}

func usesLastRow(expression *ast.Node, rows *ast.Node, owner *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth > 6 {
		return false
	}
	value := skipOuterExpressions(expression)
	if ast.IsIdentifier(value) {
		initializer := collections.LocalInitializer(value, owner, typeChecker)
		return initializer != nil && usesLastRow(initializer, rows, owner, typeChecker, depth+1)
	}
	if ast.IsElementAccessExpression(value) && collections.SameBinding(expressionOf(value), rows, typeChecker) {
		index := tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression)
		if !ast.IsBinaryExpression(index) {
			return false
		}
		binary := index.AsBinaryExpression()
		return ast.IsPropertyAccessExpression(binary.Left) &&
			binary.Left.Name().Text() == "length" &&
			collections.SameBinding(expressionOf(binary.Left), rows, typeChecker) &&
			binary.OperatorToken.Kind == ast.KindMinusToken &&
			isOneLiteral(binary.Right)
	}
	if !ast.IsCallExpression(value) ||
		!ast.IsPropertyAccessExpression(expressionOf(value)) ||
		expressionOf(value).Name().Text() != "at" ||
		!collections.SameBinding(expressionOf(expressionOf(value)), rows, typeChecker) ||
		len(astkit.Arguments(value)) != 1 {
		return false
	}
	argument := astkit.Arguments(value)[0]
	return ast.IsPrefixUnaryExpression(argument) &&
		argument.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		isOneLiteral(argument.AsPrefixUnaryExpression().Operand)
}

func hasKeysetBoundary(predicate *ast.Node, field string, operator string, cursor *ast.Node, typeChecker *checker.Checker) bool {
	if predicate == nil {
		return false
	}
	value := skipOuterExpressions(predicate)
	if ast.IsConditionalExpression(value) && collections.SameBinding(value.AsConditionalExpression().Condition, cursor, typeChecker) {
		return hasKeysetBoundary(tsx.Unreparse(value.AsConditionalExpression().WhenTrue), field, operator, cursor, typeChecker)
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	properties := value.AsObjectLiteralExpression().Properties.Nodes
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			return hasKeysetBoundary(tsx.Unreparse(property.AsSpreadAssignment().Expression), field, operator, cursor, typeChecker)
		}
		if property.Name() == nil || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		if property.Name().Text() == field {
			if !ast.IsPropertyAssignment(property) {
				return false
			}
			bound := collections.ReadProperty(tsx.Unreparse(property.AsPropertyAssignment().Initializer), operator)
			return bound != nil && collections.SameBinding(bound, cursor, typeChecker)
		}
	}
	return false
}

func mightSkipCursor(node *ast.Node, update *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsContinueStatement(node) {
		return true
	}
	if ast.IsIdentifier(node) &&
		node != update &&
		node.Text() == update.Text() &&
		ast.IsAssignmentTarget(node) &&
		collections.SameBinding(node, update, typeChecker) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return mightSkipCursor(child, update, typeChecker) })
}

func advancesPageCursor(call model.QueryCall, owner model.RepeatOwner, options *ast.Node, typeChecker *checker.Checker) bool {
	if !isPageScan(owner) {
		return false
	}
	if _, hasBatchSize := collections.FixedBatchSize(collections.ReadProperty(options, "take"), typeChecker); !hasBatchSize ||
		!ast.IsBlock(owner.Statement()) {
		return false
	}
	order := collections.ReadProperty(options, "orderBy")
	if order == nil || !ast.IsObjectLiteralExpression(order) || len(order.AsObjectLiteralExpression().Properties.Nodes) != 1 {
		return false
	}
	sort := order.AsObjectLiteralExpression().Properties.Nodes[0]
	if !ast.IsPropertyAssignment(sort) ||
		ast.IsComputedPropertyName(sort.Name()) ||
		sort.Name().Text() == "" ||
		!ast.IsStringLiteralLike(tsx.Unreparse(sort.AsPropertyAssignment().Initializer)) {
		return false
	}
	sortField := sort.Name().Text()
	direction := tsx.Unreparse(sort.AsPropertyAssignment().Initializer).Text()
	if direction != "asc" && direction != "desc" {
		return false
	}
	if !ast.IsAwaitExpression(parentOf(call)) || !ast.IsVariableDeclaration(parentOf(parentOf(call))) {
		return false
	}
	declaration := parentOf(parentOf(call))
	rows := declaration.Name()
	if !coresyntaxast.HasBitFlag(parentOf(declaration).Flags, ast.NodeFlagsConst) || !ast.IsIdentifier(rows) {
		return false
	}
	boundOperator := "lt"
	if direction == "asc" {
		boundOperator = "gt"
	}
	for _, statement := range tsx.Statements(owner.Statement()) {
		if statement.Pos() < call.End() || !ast.IsExpressionStatement(statement) {
			continue
		}
		assignmentNode := tsx.Unreparse(statement.AsExpressionStatement().Expression)
		if !ast.IsBinaryExpression(assignmentNode) {
			continue
		}
		assignment := assignmentNode.AsBinaryExpression()
		if assignment.OperatorToken.Kind != ast.KindEqualsToken ||
			!ast.IsIdentifier(assignment.Left) ||
			!ast.IsPropertyAccessExpression(assignment.Right) ||
			assignment.Right.Name().Text() != sortField ||
			!usesLastRow(expressionOf(assignment.Right), rows, owner, typeChecker, 0) {
			continue
		}
		cursor := assignment.Left
		var binding *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(cursor); symbol != nil {
			binding = symbol.ValueDeclaration
		}
		if binding == nil || sourceFileOf(binding) != sourceFileOf(owner) || binding.End() > owner.Pos() {
			continue
		}
		strict := hasKeysetBoundary(collections.ReadProperty(options, "where"), sortField, boundOperator, cursor, typeChecker)
		unique := collections.ReadProperty(collections.ReadProperty(options, "cursor"), sortField)
		skip := collections.ReadProperty(options, "skip")
		skipsCursor := unique != nil && collections.SameBinding(unique, cursor, typeChecker) && skip != nil && isOneLiteral(skip)
		if (strict || skipsCursor) && !mightSkipCursor(owner.Statement(), cursor, typeChecker) {
			return true
		}
	}
	return false
}
