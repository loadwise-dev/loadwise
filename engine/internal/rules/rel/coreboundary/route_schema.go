package coreboundary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func routeOption(object *ast.Node, key string) *ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if unknown || property == nil {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return property.Initializer()
	}
	return nil
}

// Only match the request parameter of a Fastify route handler. A schema on an
// arbitrary object or another hook cannot establish that validation ran.
func routeBodySchema(handler *ast.Node, typeChecker *checker.Checker) *ast.Node {
	parent := tsx.Parent(handler)
	if parent == nil || !ast.IsPropertyAssignment(parent) {
		return nil
	}
	options := tsx.Parent(parent)
	if routeOption(options, "handler") != handler {
		return nil
	}
	call := tsx.Parent(options)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	method := call.Expression()
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "route" || !ast.IsIdentifier(method.Expression()) {
		return nil
	}
	server := coreresource2.BindingOf(method.Expression(), typeChecker)
	if server == nil || !ast.IsParameterDeclaration(server) && !ast.IsVariableDeclaration(server) {
		return nil
	}
	name := tsx.DeclaredType(server)
	if !fastifyInstanceType(name, typeChecker) {
		return nil
	}
	for _, key := range []string{"attachValidation", "validatorCompiler"} {
		if option, unknown := coresyntaxast.EffectiveProperty(options, key, nil, 0); option != nil || unknown {
			return nil
		}
	}
	return routeOption(routeOption(options, "schema"), "body")
}

func fastifyInstanceType(node *ast.Node, typeChecker *checker.Checker) bool {
	if node == nil || !ast.IsTypeReferenceNode(node) {
		return false
	}
	name := node.AsTypeReferenceNode().TypeName
	if !ast.IsIdentifier(name) {
		return false
	}
	// Type providers often expose a project-wide alias of FastifyInstance.
	if symbol := typeChecker.GetSymbolAtLocation(name); symbol != nil && len(symbol.Declarations) == 1 && ast.IsTypeAliasDeclaration(symbol.Declarations[0]) {
		alias := symbol.Declarations[0].AsTypeAliasDeclaration().Type
		if !ast.IsTypeReferenceNode(alias) {
			return false
		}
		name = alias.AsTypeReferenceNode().TypeName
	}
	if !ast.IsIdentifier(name) || name.Text() != "FastifyInstance" {
		return false
	}
	binding := coreresource2.BindingOf(name, typeChecker)
	return binding != nil && ast.IsImportDeclaration(binding) && binding.AsImportDeclaration().ModuleSpecifier.Text() == "fastify"
}

func zodCall(value *ast.Node, method string, typeChecker *checker.Checker) bool {
	if value == nil || !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) {
		return false
	}
	callee := value.Expression()
	if callee.Name().Text() != method || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	binding := coreresource2.BindingOf(callee.Expression(), typeChecker)
	return binding != nil && ast.IsImportDeclaration(binding) && binding.AsImportDeclaration().ModuleSpecifier.Text() == "zod"
}

func requiredRouteArray(handler, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(receiver) || !ast.IsPropertyAccessExpression(receiver.Expression()) || receiver.Expression().Name().Text() != "body" {
		return false
	}
	body := routeBodySchema(handler, typeChecker)
	if body != nil && ast.IsIdentifier(body) {
		symbol := typeChecker.GetSymbolAtLocation(body)
		if ast.IsShorthandPropertyAssignment(tsx.Parent(body)) {
			symbol = typeChecker.GetShorthandAssignmentValueSymbol(tsx.Parent(body))
		}
		if symbol == nil {
			return false
		}
		if symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = typeChecker.GetAliasedSymbol(symbol)
		}
		if symbol == nil {
			return false
		}
		body = coreresource.ConstInitializerOf(symbol.ValueDeclaration)
	}
	// Refinements constrain the same value. Optional, nullable and transforming
	// schemas can change what reaches the handler and must not be stripped.
	body = withoutRefinements(body)
	if !zodCall(body, "object", typeChecker) || len(tsx.Arguments(body)) != 1 {
		return false
	}
	field := withoutRefinements(routeOption(tsx.Arguments(body)[0], receiver.Name().Text()))
	if zodCall(field, "array", typeChecker) {
		return true
	}
	return field != nil && ast.IsCallExpression(field) && ast.IsPropertyAccessExpression(field.Expression()) &&
		field.Expression().Name().Text() == "array" && zodCall(field.Expression().Expression(), "object", typeChecker)
}

func withoutRefinements(value *ast.Node) *ast.Node {
	for value != nil && ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(value.Expression()) {
		switch value.Expression().Name().Text() {
		case "refine", "min", "max", "describe":
			value = value.Expression().Expression()
		default:
			return value
		}
	}
	return value
}
