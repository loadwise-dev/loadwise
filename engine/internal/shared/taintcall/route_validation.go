package taintcall

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Validation a route declares next to its handler, which leaves a request field a number:
//
//	app.get('/u/:id', { schema: { params: { properties: { id: { type: 'integer' } } } } }, handler)   Fastify
//	app.get('/u/:id', param('id').isInt(), (req, res) => { if (!validationResult(req).isEmpty()) return; ... })

// fastifySchemaKeys are the schema keys that describe each part of the request.
var fastifySchemaKeys = map[string][]string{"params": {"params"}, "query": {"querystring", "query"}, "body": {"body"}}

// chainMethods keep what `isInt` proved. `not`, `if`, `custom` and `customSanitizer` do not.
var chainMethods = membershipOf([]string{"isInt", "toInt", "optional", "exists", "notEmpty", "bail", "withMessage", "trim", "escape", "isNumeric", "isLength"})

// isRouteNumber is true when the route's own validation makes `name` of the request part read at source a number before
// use runs.
func isRouteNumber(source *ast.Node, name string, use *ast.Node, typeChecker *checker.Checker) bool {
	if source == nil || use == nil || !ast.IsPropertyAccessExpression(source) {
		return false
	}
	part := source.Name().Text()
	schemaKeys, isRequestPart := fastifySchemaKeys[part]
	request := securitybindings.StripExpression(tsx.Unreparse(source.Expression()))
	if !isRequestPart || !ast.IsIdentifier(request) {
		return false
	}
	parameter := taintpath.DeclarationOf(request, typeChecker)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	handler := tsx.Parent(parameter)
	if requestsources.IsFastifyHandler(handler) {
		return slices.ContainsFunc(schemaKeys, func(key string) bool { return fastifySchemaAdmitsOnlyNumbers(handler, key, name, typeChecker) })
	}
	call := tsx.Parent(handler)
	if !ast.IsCallExpression(call) || !slices.Contains(tsx.Arguments(call), handler) {
		return false
	}
	return isCheckedInteger(tsx.Arguments(call), part, name, typeChecker) &&
		taintpath.IsGuardedByCondition(use, func(condition *ast.Node, truth bool) bool {
			return truth && isEmptyValidationResult(condition, parameter, typeChecker)
		})
}

// objectValue is the value of a key in an object literal, read through a const. A spread can replace the key.
func objectValue(object *ast.Node, key string, typeChecker *checker.Checker) *ast.Node {
	object = literalValue(object, typeChecker)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	var value *ast.Node
	for _, property := range object.Properties() {
		if ast.IsSpreadAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return nil
		}
		if property.Name().Text() != key {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		} else if ast.IsShorthandPropertyAssignment(property) {
			value = property.Name()
		}
	}
	return literalValue(value, typeChecker)
}

func literalValue(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if node == nil {
		return nil
	}
	value := securitybindings.StripExpression(tsx.Unreparse(node))
	if !ast.IsIdentifier(value) {
		return value
	}
	if parent := tsx.Parent(value); ast.IsShorthandPropertyAssignment(parent) {
		symbol := typeChecker.GetShorthandAssignmentValueSymbol(parent)
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
			return nil
		}
		value = symbol.ValueDeclaration.Name()
	}
	return securitybindings.StripExpression(sharedmisc.ConstInitializer(value, typeChecker))
}

// fastifySchemaAdmitsOnlyNumbers: Fastify validates before the handler runs and answers 400 itself, unless the route
// attaches the error to the request or the file replaces the validator. A hook can run before validation.
func fastifySchemaAdmitsOnlyNumbers(handler *ast.Node, key string, name string, typeChecker *checker.Checker) bool {
	options := tsx.Parent(handler)
	if ast.IsCallExpression(options) {
		arguments := tsx.Arguments(options)
		if len(arguments) != 3 || arguments[2] != handler {
			return false
		}
		options = arguments[1]
	} else {
		property := options
		if ast.IsMethodDeclaration(handler) {
			property = handler
		}
		if property.Name() == nil || !ast.IsIdentifier(property.Name()) || property.Name().Text() != "handler" {
			return false
		}
		options = tsx.Parent(property)
	}
	if objectValue(options, "attachValidation", typeChecker) != nil || objectValue(options, "validatorCompiler", typeChecker) != nil ||
		strings.Contains(ast.GetSourceFileOfNode(handler).Text(), "setValidatorCompiler") {
		return false
	}
	properties := objectValue(objectValue(objectValue(options, "schema", typeChecker), key, typeChecker), "properties", typeChecker)
	fieldType := objectValue(objectValue(properties, name, typeChecker), "type", typeChecker)
	return fieldType != nil && ast.IsStringLiteralLike(fieldType) && (fieldType.Text() == "integer" || fieldType.Text() == "number")
}

// isCheckedInteger: an express-validator chain among the route's middleware checks the field with `isInt()`. A path
// parameter is always text. A body field can be a nested array that `isInt` only reads the first element of, so there
// `toInt()` has to replace the value; a query field stays reported, since Express 5 parses the query again on each read.
func isCheckedInteger(middleware []*ast.Node, part string, name string, typeChecker *checker.Checker) bool {
	if part == "query" {
		return false
	}
	return slices.ContainsFunc(middleware, func(argument *ast.Node) bool {
		value := literalValue(argument, typeChecker)
		if value == nil {
			return false
		}
		if ast.IsArrayLiteralExpression(value) {
			return isCheckedInteger(value.Elements(), part, name, typeChecker)
		}
		methods := map[string]bool{}
		for ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(value.Expression()) {
			method := value.Expression().Name().Text()
			if !chainMethods[method] {
				return false
			}
			methods[method] = true
			value = securitybindings.StripExpression(tsx.Unreparse(value.Expression().Expression()))
		}
		if !ast.IsCallExpression(value) || !methods["isInt"] || (part == "body" && !methods["toInt"]) {
			return false
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(value.Expression()), typeChecker)
		field := argumentAt(tsx.Arguments(value), 0)
		return binding != nil && binding.Module == "express-validator" && binding.Exported != nil &&
			*binding.Exported == map[string]string{"params": "param", "body": "body"}[part] &&
			field != nil && ast.IsStringLiteralLike(field) && field.Text() == name
	})
}

// isEmptyValidationResult: `validationResult(req).isEmpty()`, directly or through a const.
func isEmptyValidationResult(condition *ast.Node, request *ast.Node, typeChecker *checker.Checker) bool {
	call := securitybindings.StripExpression(condition)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "isEmpty" {
		return false
	}
	result := literalValue(call.Expression().Expression(), typeChecker)
	if result == nil || !ast.IsCallExpression(result) {
		return false
	}
	binding := securitybindings.ImportedFrom(tsx.Unreparse(result.Expression()), typeChecker)
	checked := securitybindings.StripExpression(argumentAt(tsx.Arguments(result), 0))
	return binding != nil && binding.Module == "express-validator" && binding.Exported != nil && *binding.Exported == "validationResult" &&
		checked != nil && ast.IsIdentifier(checked) && taintpath.DeclarationOf(checked, typeChecker) == request
}
