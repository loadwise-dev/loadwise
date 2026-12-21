package serviceloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func unwrap(expression *ast.Node) *ast.Node {
	return fixkit.UnwrapExpression(expression)
}

func isMethodCall(node *ast.Node) bool {
	return node != nil && ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression())
}

func references(node *ast.Node, names *jskit.Set[string]) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(child) && names.Has(child.Text()) && !isPropertyName(child) {
			found = true
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return found
}

func isPropertyName(identifier *ast.Node) bool {
	parent := identifier.Parent
	if parent == nil {
		return false
	}
	return (ast.IsPropertyAccessExpression(parent) && parent.Name() == identifier) ||
		(ast.IsPropertyAssignment(parent) && parent.Name() == identifier) ||
		(ast.IsMethodDeclaration(parent) && parent.Name() == identifier)
}

func contains(node *ast.Node, predicate func(*ast.Node) bool) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if predicate(child) {
			found = true
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return found
}

func loopNames(binding *ast.Node, body *ast.Node) *jskit.Set[string] {
	names := coresyntaxast.BindingNames(binding, nil)
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if (ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node)) && node.Name() != nil {
			coresyntaxast.BindingNames(node.Name(), names)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return names
}

func simpleParameterNames(declaration *ast.Node) []string {
	params := declaration.Parameters()
	names := make([]string, 0, len(params))
	for _, parameter := range params {
		param := parameter.AsParameterDeclaration()
		if !ast.IsIdentifier(param.Name()) || param.DotDotDotToken != nil || param.Initializer != nil {
			return nil
		}
		names = append(names, param.Name().Text())
	}
	return names
}

func objectProperty(object *ast.Node, key string) *ast.Node {
	for _, property := range object.AsObjectLiteralExpression().Properties.Nodes {
		if (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) &&
			ast.IsIdentifier(property.Name()) && property.Name().Text() == key {
			return property
		}
	}
	return nil
}

func queryCall(expression *ast.Node) *ast.Node {
	value := unwrap(expression)
	call := value
	if ast.IsAwaitExpression(value) {
		call = unwrap(value.Expression())
	}
	if isMethodCall(call) {
		return call
	}
	return nil
}

func hasModifier(declaration *ast.Node, kind ast.Kind) bool {
	if !ast.CanHaveModifiers(declaration) {
		return false
	}
	modifiers := declaration.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == kind {
			return true
		}
	}
	return false
}

func lastSegment(qualifiedName string) string {
	segments := strings.Split(qualifiedName, ".")
	return segments[len(segments)-1]
}

func holdsNestedValue(data *ast.Node) bool {
	return contains(data, func(node *ast.Node) bool {
		return node != data && (ast.IsObjectLiteralExpression(node) || ast.IsFunctionLike(node) || ast.IsAwaitExpression(node))
	})
}
