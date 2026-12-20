// Port of lib/reliability/cloned-error-stack.ts.
package coreboundary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var diagnosticMethod = jsre.MustCompile(`^(?:log|info|warn|error|debug|trace)$`, "")
var diagnosticOwner = jsre.MustCompile(`^(?:console|_?logger|_?log)$`, "i")

// `{ ...error, stack: error.stack }` keeps the trace only when the final `stack` reads, in place,
// the stack of a spread value. Spread sources must be plain references, so equal text in the same
// literal names the same binding, and with a checker their type must declare `stack`.
// PreservesStackOnClonedObject ports preservesStackOnClonedObject; typeChecker may be nil.
func PreservesStackOnClonedObject(node *ast.Node, typeChecker *checker.Checker) bool {
	spreadSources := map[string]bool{}
	for _, property := range node.Properties() {
		if !ast.IsSpreadAssignment(property) {
			continue
		}
		source := sharedmisc.UnwrapExpression(property.Expression())
		if isPlainReference(source) && declaresStack(source, typeChecker) {
			spreadSources[textOf(source)] = true
		}
	}
	preserved := false
	for _, property := range node.Properties() {
		if name, ok := coresyntaxast.StaticPropertyName(propertyNameOf(property), nil); ast.IsPropertyAssignment(property) && ok && name == "stack" {
			preserved = isSpreadStackRead(sharedmisc.UnwrapExpression(property.Initializer()), spreadSources)
		} else if mayDefineStack(property) {
			preserved = false
		}
	}
	return preserved
}

// propertyNameOf is `property.name` of an object literal element; nil for a spread, which has no name.
func propertyNameOf(property *ast.Node) *ast.Node {
	if ast.IsSpreadAssignment(property) {
		return nil
	}
	return property.Name()
}

// Spreads, accessors, methods and unresolved computed keys can all replace a copied `stack`; a
// spread object literal cannot when none of its own properties can.
func mayDefineStack(property *ast.Node) bool {
	if ast.IsSpreadAssignment(property) {
		source := sharedmisc.UnwrapExpression(property.Expression())
		if !ast.IsObjectLiteralExpression(source) {
			return true
		}
		for _, inner := range source.Properties() {
			if mayDefineStack(inner) {
				return true
			}
		}
		return false
	}
	name, ok := coresyntaxast.StaticPropertyName(propertyNameOf(property), nil)
	return !ok || name == "stack"
}

func isPlainReference(expression *ast.Node) bool {
	if ast.IsIdentifier(expression) || expression.Kind == ast.KindThisKeyword {
		return true
	}
	return ast.IsPropertyAccessExpression(expression) &&
		expression.AsPropertyAccessExpression().QuestionDotToken == nil &&
		isPlainReference(sharedmisc.UnwrapExpression(expressionOf(expression)))
}

func declaresStack(source *ast.Node, typeChecker *checker.Checker) bool {
	return typeChecker == nil || typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(source), "stack") != nil
}

// Only cross diagnostic statements with literal or serialized arguments. Passing
// the guarded object to an arbitrary helper could replace the error before the copy.
func diagnostic(statement *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(expressionOf(statement)) {
		return false
	}
	call := expressionOf(statement)
	method := expressionOf(call)
	if !ast.IsPropertyAccessExpression(method) ||
		!isPlainReference(expressionOf(method)) ||
		!diagnosticMethod.Test(method.Name().Text()) {
		return false
	}
	owner := expressionOf(method)
	name := ""
	if ast.IsIdentifier(owner) {
		name = owner.Text()
	} else if ast.IsPropertyAccessExpression(owner) {
		name = owner.Name().Text()
	}
	if !diagnosticOwner.Test(name) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if ast.IsStringLiteralLike(argument) {
			continue
		}
		if !ast.IsCallExpression(argument) ||
			!ast.IsPropertyAccessExpression(expressionOf(argument)) ||
			expressionOf(argument).Name().Text() != "stringify" ||
			!coresyntaxast.IsUnshadowedGlobal(expressionOf(expressionOf(argument)), "JSON", typeChecker) {
			return false
		}
		stringifyArguments := tsx.Arguments(argument)
		if len(stringifyArguments) == 0 {
			return false
		}
		value := stringifyArguments[0]
		var replacer, indent *ast.Node
		if len(stringifyArguments) > 1 {
			replacer = stringifyArguments[1]
		}
		if len(stringifyArguments) > 2 {
			indent = stringifyArguments[2]
		}
		matches := isPlainReference(value) &&
			(replacer == nil || replacer.Kind == ast.KindNullKeyword) &&
			(indent == nil || ast.IsNumericLiteral(indent)) &&
			len(stringifyArguments) <= 3
		if !matches {
			return false
		}
	}
	return true
}

// A missing dependency can leave a guarded result.error typed as any. The copy is
// visible, but neither the existence of the original stack nor its loss is proven.
// CopiesUnresolvedError ports copiesUnresolvedError.
func CopiesUnresolvedError(node *ast.Node, typeChecker *checker.Checker) bool {
	properties := node.Properties()
	if len(properties) != 2 || !ast.IsSpreadAssignment(properties[0]) || !ast.IsPropertyAssignment(properties[1]) {
		return false
	}
	spread, stack := properties[0], properties[1]
	source := spread.Expression()
	stackName, hasStackName := coresyntaxast.StaticPropertyName(stack.Name(), nil)
	if !ast.IsIdentifier(source) ||
		!hasStackName || stackName != "stack" ||
		!ast.IsPropertyAccessExpression(stack.Initializer()) ||
		stack.Initializer().AsPropertyAccessExpression().QuestionDotToken != nil ||
		stack.Initializer().Name().Text() != "stack" ||
		!ast.IsIdentifier(expressionOf(stack.Initializer())) ||
		typeChecker.GetSymbolAtLocation(expressionOf(stack.Initializer())) != typeChecker.GetSymbolAtLocation(source) ||
		typeChecker.GetTypeAtLocation(source).Flags()&checker.TypeFlagsAny == 0 {
		return false
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(source); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil ||
		!ast.IsBindingElement(binding) ||
		!ast.IsObjectBindingPattern(tsx.Parent(binding)) ||
		binding.Initializer() != nil ||
		binding.AsBindingElement().DotDotDotToken != nil ||
		!ast.IsIdentifier(binding.Name()) {
		return false
	}
	bindingKey := binding.AsBindingElement().PropertyName
	if bindingKey == nil {
		bindingKey = binding.Name()
	}
	if keyName, ok := coresyntaxast.StaticPropertyName(bindingKey, nil); !ok || keyName != "error" {
		return false
	}
	bindingPattern := tsx.Parent(binding)
	declaration := tsx.Parent(bindingPattern)
	if !ast.IsVariableDeclaration(declaration) ||
		!ast.IsVariableDeclarationList(tsx.Parent(declaration)) ||
		!coresyntaxast.IsConstDeclaration(declaration) ||
		tsx.DeclaredType(declaration) != nil ||
		declaration.Initializer() == nil ||
		!isPlainReference(declaration.Initializer()) {
		return false
	}
	declarationList := tsx.Parent(declaration)
	block := tsx.Parent(tsx.Parent(declarationList))
	thrown := tsx.Parent(sharedmisc.OutermostExpression(node))
	if !ast.IsBlock(block) ||
		!ast.IsIfStatement(tsx.Parent(block)) ||
		tsx.Parent(block).AsIfStatement().ThenStatement != block ||
		!ast.IsThrowStatement(thrown) ||
		tsx.Parent(thrown) != block ||
		len(declarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		len(bindingPattern.AsBindingPattern().Elements.Nodes) != 1 {
		return false
	}
	statements := tsx.Statements(block)
	index := -1
	for position, statement := range statements {
		if statement == thrown {
			index = position
			break
		}
	}
	if index-1 < 0 || statements[index-1] != tsx.Parent(declarationList) {
		return false
	}
	for _, statement := range statements[:index-1] {
		if !diagnostic(statement, typeChecker) {
			return false
		}
	}
	guard := tsx.Parent(block).AsIfStatement().Expression
	if !ast.IsPropertyAccessExpression(guard) ||
		guard.Name().Text() != "error" ||
		textOf(expressionOf(guard)) != textOf(declaration.Initializer()) {
		return false
	}
	// The final property can lack a symbol on both sides when the receiver is any.
	// Compare the roots so a shadowed receiver cannot match by spelling alone.
	root := func(expression *ast.Node) *ast.Node {
		for ast.IsPropertyAccessExpression(expression) {
			expression = expressionOf(expression)
		}
		return expression
	}
	symbol := typeChecker.GetSymbolAtLocation(root(expressionOf(guard)))
	return symbol != nil && symbol == typeChecker.GetSymbolAtLocation(root(declaration.Initializer()))
}

func isSpreadStackRead(value *ast.Node, spreadSources map[string]bool) bool {
	if !(ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)) || accessQuestionDot(value) != nil {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(value)
	return ok && name == "stack" && spreadSources[textOf(sharedmisc.UnwrapExpression(expressionOf(value)))]
}
