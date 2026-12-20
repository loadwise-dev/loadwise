// Port of lib/security/exposure/local-response-payload.ts.
package exposurecors

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isPrimitiveLiteral(expression *ast.Node) bool {
	value := unwrap(expression)
	return ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || value.Kind == ast.KindNullKeyword || value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword
}

// A direct return or h3 createError with only this data reference and literal options. These shapes
// cannot execute another argument expression between the write and the consumption of the object.
func payloadUseStatement(reference *ast.Node) *ast.Node {
	outer := tsx.Parent(reference)
	for ast.IsParenthesizedExpression(outer) {
		outer = tsx.Parent(outer)
	}
	if ast.IsReturnStatement(outer) {
		return outer
	}
	property := tsx.Parent(reference)
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return nil
	}
	options := tsx.Parent(property)
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	call := tsx.Parent(options)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	callee := unwrap(call.Expression())
	if !ast.IsIdentifier(callee) && !(ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(unwrap(callee.Expression()))) {
		return nil
	}
	statement := tsx.Parent(call)
	if !ast.IsReturnStatement(statement) && !ast.IsThrowStatement(statement) {
		return nil
	}
	for _, entry := range options.Properties() {
		if entry == property {
			continue
		}
		if !ast.IsPropertyAssignment(entry) {
			return nil
		}
		if _, ok := secexposure.NameText(entry.Name()); !ok || !isPrimitiveLiteral(entry.Initializer()) {
			return nil
		}
	}
	return statement
}

func assignedLiteralKey(statement, declaration *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if !ast.IsExpressionStatement(statement) {
		return "", false
	}
	assignment := unwrap(statement.Expression())
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return "", false
	}
	target := unwrap(assignment.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return "", false
	}
	object := unwrap(target.Expression())
	if !ast.IsIdentifier(object) {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(object)
	if symbol == nil || symbol.ValueDeclaration != declaration || !isPrimitiveLiteral(assignment.AsBinaryExpression().Right) {
		return "", false
	}
	return coresyntaxast.StaticMemberName(target)
}

func isAliasDeclaration(statement, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableStatement(statement) {
		return false
	}
	list := statement.AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if !coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) || len(declarations) != 1 {
		return false
	}
	alias := declarations[0]
	if !ast.IsIdentifier(alias.Name()) || alias.Initializer() == nil {
		return false
	}
	target := unwrap(alias.Initializer())
	if !ast.IsIdentifier(target) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	return symbol != nil && symbol.ValueDeclaration == declaration
}

func overwrittenKeys(reference, body *ast.Node, typeChecker *checker.Checker) map[string]bool {
	declaration := tsx.Parent(body)
	if !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	declared := tsx.Parent(list)
	if !ast.IsVariableStatement(declared) || !ast.IsBlock(tsx.Parent(declared)) {
		return nil
	}
	used := payloadUseStatement(reference)
	if used == nil || tsx.Parent(used) != tsx.Parent(declared) {
		return nil
	}
	statements := tsx.Statements(tsx.Parent(declared))
	writeStart, writeEnd := slices.Index(statements, declared)+1, slices.Index(statements, used)
	if writeStart >= writeEnd {
		return nil
	}
	ownKeys := map[string]bool{}
	for _, property := range body.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		key, ok := secexposure.NameText(property.Name())
		if !ok || key == "__proto__" {
			return nil
		}
		ownKeys[key] = true
	}
	written := map[string]bool{}
	for _, statement := range statements[writeStart:writeEnd] {
		if isAliasDeclaration(statement, declaration, typeChecker) {
			continue
		}
		key, ok := assignedLiteralKey(statement, declaration, typeChecker)
		// An unmodelled statement may alias the object or replace a field again.
		if !ok || !ownKeys[key] {
			return nil
		}
		written[key] = true
	}
	return written
}

type suppressionMap map[*model.SecurityRuleContext]func(*ast.Node) bool

var suppressedNodes = rule.NewKey[suppressionMap](unitID + ".suppressedNodes")

func IsSuppressedPayloadNode(node *ast.Node, context *model.SecurityRuleContext) bool {
	isSuppressed := suppressedNodes.InFile(context.Context, func() suppressionMap { return suppressionMap{} })[context]
	return isSuppressed != nil && isSuppressed(node)
}

func LocalResponseContext(body *ast.Node, reference *ast.Node, context *model.SecurityRuleContext) *model.SecurityRuleContext {
	if !ast.IsIdentifier(reference) || !ast.IsObjectLiteralExpression(body) {
		return context
	}
	overwritten := overwrittenKeys(reference, body, context.Checker)
	if overwritten == nil {
		return context
	}
	isSuppressed := func(node *ast.Node) bool {
		property := tsx.FindAncestor(node, func(candidate *ast.Node) bool { return tsx.Parent(candidate) == body })
		if property == nil || !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return false
		}
		key, ok := secexposure.NameText(property.Name())
		return ok && overwritten[key]
	}
	suppressed := suppressedNodes.InFile(context.Context, func() suppressionMap { return suppressionMap{} })
	wrapped := *context
	reporting := *context.Context
	reporting.Reporter = func(_ *rule.Context, node *ast.Node, ruleID, message, reason string, details *rule.Object) {
		if !isSuppressed(node) {
			context.Report(node, ruleID, message, reason, details)
		}
	}
	wrapped.Context = &reporting
	suppressed[&wrapped] = isSuppressed
	return &wrapped
}
