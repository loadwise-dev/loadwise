package serviceloops

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var (
	arrayProducingMethods = jskit.NewSet("map", "filter", "slice", "concat", "flatMap", "toSorted", "split")
	awaitedListMethods    = jskit.NewSet("findMany", "find", "findBy", "findAll")
	arrayTypeNames        = jskit.NewSet("Array", "ReadonlyArray")
	oneShotTypeNames      = jskit.NewSet(
		"Iterable",
		"IterableIterator",
		"Iterator",
		"Generator",
		"AsyncIterable",
		"AsyncIterableIterator",
		"AsyncGenerator",
	)
)

func typeKind(source *ast.SourceFile, typeNode *ast.Node) string {
	if ast.IsArrayTypeNode(typeNode) || ast.IsTupleTypeNode(typeNode) {
		return "array"
	}
	if ast.IsTypeOperatorNode(typeNode) {
		return typeKind(source, typeNode.AsTypeOperatorNode().Type)
	}
	if !ast.IsTypeReferenceNode(typeNode) {
		return "iterable"
	}
	name := fixkit.TextOf(source, typeNode.AsTypeReferenceNode().TypeName)
	if arrayTypeNames.Has(name) {
		return "array"
	}
	if !oneShotTypeNames.Has(name) {
		return "iterable"
	}
	return ""
}

func declarationOf(identifier *ast.Node) *ast.Node {
	name := identifier.Text()
	for scope := identifier.Parent; scope != nil; scope = scope.Parent {
		if ast.IsFunctionLike(scope) {
			for _, candidate := range scope.Parameters() {
				if ast.IsIdentifier(candidate.Name()) && candidate.Name().Text() == name {
					return candidate
				}
			}
		}
		if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
			continue
		}
		var statements []*ast.Node
		if ast.IsBlock(scope) {
			statements = scope.AsBlock().Statements.Nodes
		} else {
			statements = scope.AsSourceFile().Statements.Nodes
		}
		for _, statement := range statements {
			if !ast.IsVariableStatement(statement) {
				continue
			}
			if declared := declarationNamed(statement, name); declared != nil {
				return declared
			}
		}
	}
	return nil
}

func declarationNamed(statement *ast.Node, name string) *ast.Node {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		declName := declaration.Name()
		if ast.IsIdentifier(declName) && declName.Text() == name {
			return declaration
		}
		if !ast.IsObjectBindingPattern(declName) {
			continue
		}
		for _, element := range declName.Elements() {
			if ast.IsIdentifier(element.Name()) && element.Name().Text() == name {
				return element
			}
		}
	}
	return nil
}

func isCollectionArrayExpression(source *ast.SourceFile, expression *ast.Node) bool {
	value := ast.SkipParentheses(expression)
	if ast.IsArrayLiteralExpression(value) {
		return true
	}
	if ast.IsAwaitExpression(value) {
		call := ast.SkipParentheses(value.Expression())
		return ast.IsCallExpression(call) &&
			ast.IsPropertyAccessExpression(call.Expression()) &&
			awaitedListMethods.Has(call.Expression().AsPropertyAccessExpression().Name().Text())
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) {
		return false
	}
	callee := fixkit.TextOf(source, value.Expression())
	if arrayProducingMethods.Has(value.Expression().AsPropertyAccessExpression().Name().Text()) {
		return true
	}
	switch callee {
	case "Array.from", "Array.of", "Object.keys", "Object.values", "Object.entries":
		return true
	}
	return false
}

func collectionKind(source *ast.SourceFile, expression *ast.Node) string {
	if !ast.IsIdentifier(expression) {
		return "iterable"
	}
	declaration := declarationOf(expression)
	if declaration == nil {
		return "iterable"
	}
	if ast.IsBindingElement(declaration) {
		elem := declaration.AsBindingElement()
		bindingKey := elem.PropertyName
		if bindingKey == nil {
			bindingKey = elem.Name()
		}
		var name string
		if bindingKey != nil &&
			!ast.IsComputedPropertyName(bindingKey) &&
			!ast.IsObjectBindingPattern(bindingKey) &&
			!ast.IsArrayBindingPattern(bindingKey) {
			name = bindingKey.Text()
		}
		parentDecl := declaration.Parent.Parent
		var initializer *ast.Node
		if parentDecl != nil && ast.IsVariableDeclaration(parentDecl) && parentDecl.Initializer() != nil {
			initializer = ast.SkipParentheses(parentDecl.Initializer())
		}
		var call *ast.Node
		if initializer != nil && ast.IsAwaitExpression(initializer) {
			call = ast.SkipParentheses(initializer.Expression())
		}
		pgRows := name == "rows" &&
			call != nil &&
			ast.IsCallExpression(call) &&
			ast.IsPropertyAccessExpression(call.Expression()) &&
			call.Expression().AsPropertyAccessExpression().Name().Text() == "query"
		if pgRows {
			return "array"
		}
		return ""
	}
	if typeNode := declaration.Type(); typeNode != nil {
		return typeKind(source, typeNode)
	}
	if ast.IsParameterDeclaration(declaration) {
		return "iterable"
	}
	initializer := declaration.Initializer()
	if initializer == nil {
		return ""
	}
	if isCollectionArrayExpression(source, initializer) {
		return "array"
	}
	unwrapped := ast.SkipParentheses(initializer)
	if ast.IsNewExpression(unwrapped) {
		callee := fixkit.TextOf(source, unwrapped.Expression())
		if callee == "Set" || callee == "Map" {
			return "iterable"
		}
	}
	if ast.IsAsExpression(unwrapped) || ast.IsSatisfiesExpression(unwrapped) {
		return typeKind(source, unwrapped.Type())
	}
	return ""
}
