package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func safeDeclaration(declaration *ast.Node, event string) bool {
	name := declaration.Name()
	if !ast.IsIdentifier(name) || name.Text() == event {
		return false
	}
	if declaration.Initializer() == nil {
		return true
	}
	value := skipOuterExpressions(declaration.Initializer())
	return ast.IsLiteralExpression(value) ||
		ast.IsArrowFunction(value) ||
		ast.IsFunctionExpression(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// replacesGlobalLog: the TS memoizes the answer per source file in a module-level WeakMap. Go has no package-level
// mutable state and this function has no context to key a cache on, so the answer is computed on every call; it only
// runs for a click handler whose statement is a `console.log` with literal arguments, and the answer does not change.
func replacesGlobalLog(file *ast.SourceFile, typeChecker *checker.Checker) bool {
	references, _ := sharedmisc.IdentifiersByName(file.AsNode()).Get("console")
	for _, reference := range references {
		access := tsx.Parent(reference)
		writesLog := (ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) &&
			access.Expression() == reference &&
			staticMemberNameIs(access, "log") &&
			(ast.IsAssignmentTarget(access) || ast.IsDeleteExpression(tsx.Parent(access)))
		if (writesLog || ast.IsAssignmentTarget(reference)) && coresyntaxast.IsUnshadowedGlobal(reference, "console", typeChecker) {
			return true
		}
	}
	return false
}

// staticMemberNameIs is `staticMemberName(access) === name`. Go-only helper.
func staticMemberNameIs(access *ast.Node, name string) bool {
	memberName, isStatic := coresyntaxast.StaticMemberName(access)
	return isStatic && memberName == name
}

func simpleLog(expression *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(expression) || !ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) {
		return false
	}
	method := tsx.Unreparse(expression.Expression())
	if typeChecker == nil || method.Name().Text() != "log" ||
		!coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(method.Expression()), "console", typeChecker) {
		return false
	}
	for _, argument := range tsx.Arguments(expression) {
		if !ast.IsLiteralExpression(argument) {
			return false
		}
	}
	return !replacesGlobalLog(ast.GetSourceFileOfNode(expression), typeChecker)
}

// True when an inline click handler cancels the default action before anything can return, branch or wait: a form
// button whose handler does that never submits, whatever else the handler does. handler is nil for undefined, checker
// may be nil.
func cancelsDefaultFirst(
	handler *ast.Node,
	typeChecker *checker.Checker,
	effect func(expression *ast.Node, event string) handlerEffect,
) bool {
	if handler == nil || handler.BodyData().AsteriskToken != nil {
		return false
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) == 0 {
		return false
	}
	first := parameters[0]
	if first.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(first.Name()) {
		return false
	}
	event := first.Name().Text()
	body := handler.Body()
	if !ast.IsBlock(body) {
		return effect(body, event) == effectCancels
	}
	for _, statement := range tsx.Statements(body) {
		if ast.IsEmptyStatement(statement) {
			continue
		}
		if ast.IsVariableStatement(statement) {
			if !safeDeclarations(statement, event) {
				return false
			}
			continue
		}
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		expression := statement.AsExpressionStatement().Expression
		result := effect(expression, event)
		if result == effectCancels {
			return true
		}
		if result == effectActivates && !simpleLog(expression, typeChecker) {
			return false
		}
	}
	return false
}

func safeDeclarations(statement *ast.Node, event string) bool {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if !safeDeclaration(declaration, event) {
			return false
		}
	}
	return true
}
