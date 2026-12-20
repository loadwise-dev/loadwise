// Port of lib/performance/request/fetch-caller-options.ts.
package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Whether `fetch(url, { ...options })` can get a `signal` from options a helper received as a parameter.
// Only helpers no other file can call are followed: a private method or a module function that is not
// exported, whose every use in its file is a direct call passing the options as an object literal.

// lacksSignal says whether an options literal is known to carry no signal, own or inherited.
type lacksSignal func(literal *ast.Node) bool

// The options a spread names: a whole parameter, or one property destructured from a parameter.
type parameterOptions struct {
	parameter *ast.Node
	// property is nil when undefined.
	property *string
	// fallback is nil when undefined.
	fallback *ast.Node
	binding  *ast.Node
}

func parameterOptionsOf(expression *ast.Node, typeChecker *checker.Checker) *parameterOptions {
	spread := sharedmisc.UnwrapExpression(expression)
	if !ast.IsIdentifier(spread) {
		return nil
	}
	declaration := valueDeclarationAtLocation(spread, typeChecker)
	if declaration == nil {
		return nil
	}
	if ast.IsParameterDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) && declaration.AsParameterDeclaration().DotDotDotToken == nil {
		return &parameterOptions{parameter: declaration, fallback: declaration.Initializer(), binding: declaration}
	}
	if !ast.IsBindingElement(declaration) || declaration.AsBindingElement().DotDotDotToken != nil ||
		!ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
		return nil
	}
	parameter := tsx.Parent(tsx.Parent(declaration))
	key := declaration.PropertyNameOrName()
	var property *string
	if !ast.IsObjectBindingPattern(key) && !ast.IsArrayBindingPattern(key) {
		if name, ok := coresyntaxast.StaticPropertyName(key, nil); ok {
			property = &name
		}
	}
	if !ast.IsParameterDeclaration(parameter) || property == nil {
		return nil
	}
	return &parameterOptions{parameter: parameter, property: property, fallback: declaration.Initializer(), binding: declaration}
}

// valueDeclarationAtLocation is `checker.getSymbolAtLocation(node)?.valueDeclaration`.
func valueDeclarationAtLocation(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func isWriteTarget(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return tsx.Unreparse(binary.Left) == node && ast.IsAssignmentOperator(binary.OperatorToken.Kind)
	}
	return ast.IsDeleteExpression(parent) || ast.IsPrefixUnaryExpression(parent) || ast.IsPostfixUnaryExpression(parent)
}

// isOnlyRead: the helper only spreads the options or reads their members, so nothing it does can add a signal.
func isOnlyRead(binding *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(binding.Name()) {
		return false
	}
	for _, use := range coresyntaxast.ReferencesOf(binding.Name(), ast.GetSourceFileOfNode(binding).AsNode(), typeChecker) {
		parent := tsx.Parent(use)
		if ast.IsSpreadAssignment(parent) {
			continue
		}
		if !(ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == use && !isWriteTarget(parent)) {
			return false
		}
	}
	return true
}

func hasModifier(node *ast.Node, kind ast.Kind) bool {
	if !ast.CanHaveModifiers(node) || node.Modifiers() == nil {
		return false
	}
	for _, modifier := range node.Modifiers().Nodes {
		if modifier.Kind == kind {
			return true
		}
	}
	return false
}

// fileLocalName: the name every call of the helper uses, when no code outside this file can reach it. Nil when
// undefined.
func fileLocalName(helper *ast.Node) *ast.Node {
	if ast.IsMethodDeclaration(helper) && hasModifier(helper, ast.KindPrivateKeyword) {
		if ast.IsIdentifier(helper.Name()) {
			return helper.Name()
		}
		return nil
	}
	if ast.IsFunctionDeclaration(helper) && !hasModifier(helper, ast.KindExportKeyword) {
		return helper.Name()
	}
	declaration := tsx.Parent(helper)
	if (ast.IsArrowFunction(helper) || ast.IsFunctionExpression(helper)) && ast.IsVariableDeclaration(declaration) &&
		tsx.Unreparse(declaration.Initializer()) == helper && ast.IsIdentifier(declaration.Name()) &&
		!hasModifier(tsx.Parent(tsx.Parent(declaration)), ast.KindExportKeyword) {
		return declaration.Name()
	}
	return nil
}

// directCall: the call a reference to the helper makes, or nil when the reference escapes (export, alias, argument).
func directCall(reference *ast.Node) *ast.Node {
	access := reference
	if parent := tsx.Parent(reference); ast.IsPropertyAccessExpression(parent) && parent.Name() == reference {
		access = parent
	}
	call := tsx.Parent(access)
	if ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == access {
		return call
	}
	return nil
}

// callLacksSignal: the options one call passes, judged against the helper's default when it passes none.
func callLacksSignal(call *ast.Node, options *parameterOptions, lacksSignalOf lacksSignal) bool {
	index := indexOfNode(tsx.Parameters(tsx.Parent(options.parameter)), options.parameter)
	callArguments := tsx.Arguments(call)
	if index < 0 || index >= len(callArguments) {
		return false
	}
	argument := sharedmisc.UnwrapExpression(callArguments[index])
	if argument == nil || !ast.IsObjectLiteralExpression(argument) {
		return false
	}
	if options.property == nil {
		return lacksSignalOf(argument)
	}
	property, unknown := coresyntaxast.EffectiveProperty(argument, *options.property, nil, 0)
	if unknown {
		return false
	}
	if property == nil {
		return optionalFallbackLacksSignal(options.fallback, lacksSignalOf)
	}
	var value *ast.Node
	if ast.IsPropertyAssignment(property) {
		value = sharedmisc.UnwrapExpression(property.Initializer())
	}
	return value != nil && ast.IsObjectLiteralExpression(value) && lacksSignalOf(value)
}

func optionalFallbackLacksSignal(fallback *ast.Node, lacksSignalOf lacksSignal) bool {
	if fallback == nil {
		return true
	}
	value := sharedmisc.UnwrapExpression(fallback)
	return ast.IsObjectLiteralExpression(value) && lacksSignalOf(value)
}

// CallersOmitSignal is true when the spread options come from a parameter and every caller in the project passes
// options without a signal. Unknown callers or a helper other files can reach leave the answer open.
func CallersOmitSignal(expression *ast.Node, typeChecker *checker.Checker, lacksSignal func(literal *ast.Node) bool) bool {
	options := parameterOptionsOf(expression, typeChecker)
	if options == nil || !isOnlyRead(options.binding, typeChecker) {
		return false
	}
	name := fileLocalName(tsx.Parent(options.parameter))
	if name == nil {
		return false
	}
	references := coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), typeChecker)
	if len(references) == 0 {
		return false
	}
	for _, reference := range references {
		call := directCall(reference)
		if call == nil || !callLacksSignal(call, options, lacksSignal) {
			return false
		}
	}
	return true
}
