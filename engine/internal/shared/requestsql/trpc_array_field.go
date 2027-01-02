package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func soleInputUse(field, use, handler *ast.Node, context *rule.Context) bool {
	if coresyntaxast.EnclosingFunction(field) != handler {
		return false
	}
	references := coresyntaxast.ReferencesOf(field.Name(), handler, context.Checker)
	if len(references) != 1 || references[0] != use {
		return false
	}
	for _, sibling := range tsx.Parent(field).Elements() {
		if !ast.IsBindingElement(sibling) || sibling.AsBindingElement().DotDotDotToken != nil ||
			!ast.IsIdentifier(sibling.PropertyNameOrName()) ||
			sibling != field && sibling.PropertyNameOrName().Text() == field.PropertyNameOrName().Text() {
			return false
		}
	}
	return true
}

// TrpcArrayFields requires an inline object element. A separately bound item
// exposes a mutable .shape, and a nullable element can throw on its first read.
func TrpcArrayFields(handler *ast.Node, field string, context *rule.Context) map[string]*ast.Node {
	root := directInputSchema(trpcInputSchema(handler), context)
	array := zodObjectFields(root, context)[field]
	fields := zodObjectFields(zodArgument(array, "array", context), context)
	// A required z.never() field leaves only the empty array valid.
	for _, schema := range fields {
		if never := memberCall(schema, "never"); never != nil && isZodNamespace(never.receiver, context) {
			return nil
		}
	}
	return fields
}

// An empty fallback handles absent arrays, but cannot make a scalar mappable.
func ZodObjectArray(value *ast.Node, hasFallback bool, context *rule.Context) bool {
	if optional := memberCall(value, "optional"); hasFallback && optional != nil && len(optional.args) == 0 {
		value = optional.receiver
	}
	item := zodArgument(value, "array", context)
	if array := memberCall(value, "array"); array != nil && len(array.args) == 0 {
		item = array.receiver
	}
	// A discriminated union intersected with an object still requires an object.
	if intersection := memberCall(item, "and"); intersection != nil && len(intersection.args) == 1 {
		union := intersection.receiver
		if ast.IsIdentifier(union) {
			declaration := schemaConstant(union, context)
			if declaration == nil {
				return false
			}
			union = declaration.Initializer()
		}
		discriminator := memberCall(union, "discriminatedUnion")
		if discriminator == nil || len(discriminator.args) != 2 || !isZodNamespace(discriminator.receiver, context) {
			return false
		}
		item = intersection.args[0]
	}
	return zodObjectFields(item, context) != nil
}

func isZodNamespace(receiver *ast.Node, context *rule.Context) bool {
	factory := coresyntaxast.ResolveImportedBinding(receiver, context.Checker, nil)
	return factory != nil && factory.Module == "zod" && factory.Exported != nil && *factory.Exported == "z"
}

func ZodStringOutput(value *ast.Node, context *rule.Context) bool {
	// Bound total work across aliases, helper returns and all union arms.
	const maxSchemaSteps = 24
	remaining := maxSchemaSteps
	var stringOutput func(*ast.Node) bool
	stringOutput = func(schema *ast.Node) bool {
		if schema == nil || remaining == 0 {
			return false
		}
		remaining--
		if ast.IsIdentifier(schema) {
			return stringOutput(perfanalysis.InitializerOf(schema, context.Checker))
		}
		if !ast.IsCallExpression(schema) || ast.IsOptionalChain(schema) {
			return false
		}
		callee := schema.Expression()
		if ast.IsIdentifier(callee) {
			return stringOutput(schemaFactoryResult(perfanalysis.InitializerOf(callee, context.Checker)))
		}
		if !ast.IsPropertyAccessExpression(callee) || ast.IsOptionalChain(callee) {
			return false
		}
		receiver := callee.Expression()
		switch callee.Name().Text() {
		case "trim", "toLowerCase", "toUpperCase", "max", "regex":
			return stringOutput(receiver)
		case "string":
			return isZodNamespace(receiver, context)
		case "literal":
			literal := zodArgument(schema, "literal", context)
			return literal != nil && ast.IsStringLiteralLike(literal)
		case "union":
			variants := zodArgument(schema, "union", context)
			if variants == nil || !ast.IsArrayLiteralExpression(variants) || len(variants.Elements()) == 0 {
				return false
			}
			for _, variant := range variants.Elements() {
				if !stringOutput(variant) {
					return false
				}
			}
			return true
		}
		return false
	}
	return stringOutput(value)
}

func schemaConstant(value *ast.Node, context *rule.Context) *ast.Node {
	symbol := perfanalysis.ResolvedSymbol(value, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) ||
		!coresyntaxast.IsConstDeclaration(symbol.ValueDeclaration) {
		return nil
	}
	return symbol.ValueDeclaration
}

func directInputSchema(value *ast.Node, context *rule.Context) *ast.Node {
	if value == nil || !ast.IsIdentifier(value) {
		return value
	}
	declaration := schemaConstant(value, context)
	if declaration == nil {
		return nil
	}
	for _, name := range []*ast.Node{declaration.Name(), value} {
		for _, reference := range coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), context.Checker) {
			if reference != value && reference != declaration.Name() && !ast.IsImportSpecifier(tsx.Parent(reference)) &&
				!sharedmisc.IsTypeOnlyReference(reference) {
				return nil
			}
		}
	}
	return declaration.Initializer()
}

func zodObjectFields(value *ast.Node, context *rule.Context) map[string]*ast.Node {
	shape := zodArgument(value, "object", context)
	if shape == nil || !ast.IsObjectLiteralExpression(shape) {
		return nil
	}
	result := make(map[string]*ast.Node)
	for _, property := range shape.Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) || result[property.Name().Text()] != nil {
			return nil
		}
		// A colon assignment to __proto__ only sets the literal's prototype.
		if property.Name().Text() == "__proto__" {
			continue
		}
		result[property.Name().Text()] = property.Initializer()
	}
	return result
}

func schemaFactoryResult(factory *ast.Node) *ast.Node {
	if factory == nil || !ast.IsArrowFunction(factory) || coresyntaxast.IsAsyncFunction(factory) {
		return nil
	}
	body := factory.Body()
	if !ast.IsBlock(body) {
		return body
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return nil
	}
	for _, statement := range statements[:len(statements)-1] {
		if !ast.IsVariableStatement(statement) {
			return nil
		}
	}
	return statements[len(statements)-1].Expression()
}
