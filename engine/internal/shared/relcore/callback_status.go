// Port of lib/reliability/callback-status.ts.
package relcore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Object conversion can execute valueOf, toString or Symbol.toPrimitive outside the catch.
func safeConversion(node *ast.Node, checkerInstance *checker.Checker) bool {
	typ := checkerInstance.GetTypeAtLocation(node)
	members := []*checker.Type{typ}
	if typ.IsUnion() {
		members = typ.Types()
	}
	safe := checker.TypeFlagsNumberLike |
		checker.TypeFlagsStringLike |
		checker.TypeFlagsBooleanLike |
		checker.TypeFlagsNull |
		checker.TypeFlagsUndefined
	for _, member := range members {
		if member.Flags()&safe == 0 {
			return false
		}
	}
	return true
}

func unsafeConversion(node *ast.Node, checkerInstance *checker.Checker) bool {
	if ast.IsTemplateSpan(node) {
		return !safeConversion(node.Expression(), checkerInstance)
	}
	if ast.IsPrefixUnaryExpression(node) {
		prefix := node.AsPrefixUnaryExpression()
		return prefix.Operator != ast.KindExclamationToken && !safeConversion(prefix.Operand, checkerInstance)
	}
	if !ast.IsBinaryExpression(node) {
		return false
	}
	binary := node.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken,
		ast.KindExclamationEqualsEqualsToken,
		ast.KindAmpersandAmpersandToken,
		ast.KindBarBarToken,
		ast.KindQuestionQuestionToken:
		return false
	default:
		return !safeConversion(binary.Left, checkerInstance) || !safeConversion(binary.Right, checkerInstance)
	}
}

func nullable(node *ast.Node, checkerInstance *checker.Checker) bool {
	receiver := checkerInstance.GetTypeAtLocation(node)
	members := []*checker.Type{receiver}
	if receiver.IsUnion() {
		members = receiver.Types()
	}
	for _, member := range members {
		if member.Flags()&(checker.TypeFlagsNull|checker.TypeFlagsUndefined) != 0 {
			return true
		}
	}
	return false
}

func unsafeRead(access *ast.Node, checkerInstance *checker.Checker) bool {
	accessName := access.Name()
	if symbol := checkerInstance.GetSymbolAtLocation(accessName); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if ast.IsGetAccessorDeclaration(declaration) {
				return true
			}
		}
	}
	if access.AsPropertyAccessExpression().QuestionDotToken != nil {
		return false
	}
	// A non-null assertion changes the type but does not guard the runtime read.
	receiver := ast.SkipOuterExpressions(access.Expression(), ast.OEKAll)
	if !nullable(receiver, checkerInstance) {
		return false
	}
	if !ast.IsOptionalChain(access) || !ast.IsPropertyAccessExpression(receiver) {
		return true
	}
	// In state?.detail.value the chain contributes undefined even when detail is required.
	field := checkerInstance.GetSymbolAtLocation(receiver.Name())
	if field != nil && len(field.Declarations) > 0 {
		for _, declaration := range field.Declarations {
			if nullable(declaration, checkerInstance) {
				return true
			}
		}
		return false
	}
	return field != nil && field.ValueDeclaration != nil && nullable(field.ValueDeclaration, checkerInstance)
}

// A status result constructed after a catch can itself fail. Permit only reads and data
// construction. The contextual finding still asks about properties supplied at runtime.
func performsWork(root *ast.Node, checkerInstance *checker.Checker) bool {
	unsafe := false
	relmisc.WalkNodes(root, func(node *ast.Node) bool {
		unsafe = ast.IsCallExpression(node) ||
			ast.IsAwaitExpression(node) ||
			ast.IsDeleteExpression(node) ||
			unsafeConversion(node, checkerInstance) ||
			((ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node)) && ast.IsAssignmentTarget(node)) ||
			ast.IsTaggedTemplateExpression(node) ||
			ast.IsElementAccessExpression(node) ||
			ast.IsSpreadAssignment(node) ||
			ast.IsSpreadElement(node) ||
			ast.IsFunctionLike(node) ||
			ast.IsClassLike(node) ||
			(ast.IsPropertyAccessExpression(node) && unsafeRead(node, checkerInstance)) ||
			(ast.IsNewExpression(node) && newExpressionPerformsWork(node, checkerInstance))
		return unsafe
	}, nil)
	return unsafe
}

func newExpressionPerformsWork(node *ast.Node, checkerInstance *checker.Checker) bool {
	arguments := node.Arguments()
	return !coresyntaxast.IsUnshadowedGlobal(node.Expression(), "Error", checkerInstance) ||
		len(arguments) > 1 ||
		(len(arguments) > 0 && !safeConversion(arguments[0], checkerInstance))
}

func ReturnsStatus(statement *ast.Node, checkerInstance *checker.Checker) bool {
	if ast.IsBlock(statement) {
		for _, child := range tsx.Statements(statement) {
			if !ReturnsStatus(child, checkerInstance) {
				return false
			}
		}
		return true
	}
	if ast.IsIfStatement(statement) {
		ifStatement := statement.AsIfStatement()
		return !performsWork(ifStatement.Expression, checkerInstance) &&
			ReturnsStatus(ifStatement.ThenStatement, checkerInstance) &&
			(ifStatement.ElseStatement == nil || ReturnsStatus(ifStatement.ElseStatement, checkerInstance))
	}
	if !ast.IsReturnStatement(statement) {
		return false
	}
	var value *ast.Node
	if statement.Expression() != nil {
		value = ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	}
	if value == nil || coresyntaxast.IsUnshadowedGlobal(value, "undefined", checkerInstance) {
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !(ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) ||
			!(ast.IsIdentifier(property.Name()) || ast.IsStringLiteralLike(property.Name())) ||
			property.Name().Text() == "then" ||
			property.Name().Text() == "__proto__" {
			return false
		}
	}
	return !performsWork(value, checkerInstance)
}

// GuardedRead: a guarded read can fill a local before the helper turns the result into a status object.
// Returns the try statement, or nil where the TS returns undefined.
func GuardedRead(body *ast.Node, checkerInstance *checker.Checker) *ast.Node {
	statements := tsx.Statements(body)
	index := -1
	for position, statement := range statements {
		if ast.IsTryStatement(statement) {
			index = position
			break
		}
	}
	if index < 0 {
		return nil
	}
	for _, statement := range statements[:index] {
		if !ast.IsVariableStatement(statement) {
			return nil
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsIdentifier(declaration.Name()) || declaration.Initializer() != nil {
				return nil
			}
		}
	}
	for _, statement := range statements[index+1:] {
		if !ReturnsStatus(statement, checkerInstance) {
			return nil
		}
	}
	return statements[index]
}
