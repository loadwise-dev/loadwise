// Port of lib/security/exposure/graphql-error-options.ts.
package exposurecors

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// GraphqlErrorOptionsNamespace is the `import * as` namespace of graphql-error-options.ts (see CorsNamespace for the name).
var GraphqlErrorOptionsNamespace model.SecurityCheckModule

// GraphQL options that send error stacks or unmasked error messages to clients.
const (
	graphqlErrorOptionsStackRuleId     = "error-stack-in-response"
	graphqlErrorOptionsStackMessage    = "This GraphQL server sends error stacks to clients, which reveal file paths, dependencies and code structure. Keep stacks in server logs."
	graphqlErrorOptionsDatabaseRuleId  = "database-error-in-response"
	graphqlErrorOptionsDatabaseMessage = "This GraphQL server sends raw resolver error messages to clients, so driver errors reveal table, column and constraint names. Keep error masking on."
	unmaskedReason                     = "Yoga stops masking unexpected errors; confirm no resolver can throw a database driver error."
	stacktraceOption                   = "includeStacktraceInErrorResponses"
	maskingOption                      = "maskedErrors"
)

// Apollo and Nest formatError, Mercurius errorFormatter, express-graphql customFormatErrorFn.
func formatterOptions(name string) bool {
	return name == "formatError" || name == "errorFormatter" || name == "customFormatErrorFn"
}

// delete error.stack and error.stack = undefined remove the stack instead of sending it.
func isRemoval(read *ast.Node) bool {
	parent := tsx.Parent(read)
	if ast.IsDeleteExpression(parent) {
		return true
	}
	return ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == read &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
}

// A later readable property replaces property. An unreadable spread or computed key cannot be
// proven to replace it, so the visible definition stays effective.
func isEffective(object *ast.Node, name string, property *ast.Node, typeChecker *checker.Checker) bool {
	effective, unknown := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{Checker: typeChecker}, 0)
	return effective == property || unknown
}

// child is an argument of a call other than a result builder such as map.
func isLoggedArgument(parent, child *ast.Node) bool {
	if !ast.IsCallExpression(parent) || !slices.ContainsFunc(tsx.Arguments(parent), func(value *ast.Node) bool {
		return tsx.Unreparse(value) == child
	}) {
		return false
	}
	method, _ := secexposure.MethodName(parent)
	return method != "map" && method != "flatMap"
}

// child is tested by an if or a ternary expression rather than placed in the result.
func isCondition(parent, child *ast.Node) bool {
	if ast.IsIfStatement(parent) {
		return tsx.Unreparse(parent.Expression()) == child
	}
	return ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) == child
}

// The stack read reaches the formatter's result rather than a condition, a logger argument
// or a local variable whose later use is not followed.
func reachesResult(read, formatter *ast.Node) bool {
	if isRemoval(read) {
		return false
	}
	child := read
	for parent := tsx.Parent(read); parent != nil && parent != formatter; parent = tsx.Parent(parent) {
		if isCondition(parent, child) || isLoggedArgument(parent, child) || ast.IsVariableDeclaration(parent) {
			return false
		}
		child = parent
	}
	return true
}

// error.stack, error.originalError.stack or e.stack in errors.map((e) => ...): the chain
// starts at a parameter of the formatter or of a callback inside it, which holds the GraphQL error.
func readsErrorParameter(read, formatter *ast.Node, context *model.SecurityRuleContext) bool {
	receiver := unwrap(read.Expression())
	for ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver) {
		receiver = unwrap(receiver.Expression())
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return false
	}
	return tsx.FindAncestor(symbol.ValueDeclaration, func(node *ast.Node) bool { return node == formatter }) != nil
}

func stackReads(node *ast.Node, found []*ast.Node) []*ast.Node {
	if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "stack" {
		found = append(found, node)
	}
	tsx.ForEachChild(node, func(child *ast.Node) {
		found = stackReads(child, found)
	})
	return found
}

// A formatter passed by name (formatError: format or { formatError }): a function declaration
// or a const function in this file.
func namedFormatter(reference *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !ast.IsIdentifier(reference) {
		return nil
	}
	var symbol *ast.Symbol
	if parent := tsx.Parent(reference); ast.IsShorthandPropertyAssignment(parent) {
		symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = context.Checker.GetSymbolAtLocation(reference)
	}
	if symbol == nil || symbol.ValueDeclaration == nil || ast.GetSourceFileOfNode(symbol.ValueDeclaration) != context.File {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsFunctionDeclaration(declaration) {
		return declaration
	}
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		return unwrap(declaration.Initializer())
	}
	return nil
}

func checkFormatter(value *ast.Node, context *model.SecurityRuleContext) {
	formatter := namedFormatter(value, context)
	if formatter == nil {
		formatter = value
	}
	if !ast.IsArrowFunction(formatter) && !ast.IsFunctionExpression(formatter) &&
		!ast.IsFunctionDeclaration(formatter) && !ast.IsMethodDeclaration(formatter) {
		return
	}
	body := tsx.Unreparse(formatter.Body())
	if body == nil {
		return
	}
	for _, read := range stackReads(body, nil) {
		if readsErrorParameter(read, formatter, context) && reachesResult(read, formatter) && !secexposure.UnderNonProductionGuard(read) {
			context.Report(read, graphqlErrorOptionsStackRuleId, graphqlErrorOptionsStackMessage, "", nil)
		}
	}
}

// formatError(formatted, error) { ... } written as a method of the server options.
func checkMethod(method *ast.Node, context *model.SecurityRuleContext) {
	if !ast.IsIdentifier(method.Name()) || !formatterOptions(method.Name().Text()) {
		return
	}
	parent := tsx.Parent(method)
	if !ast.IsObjectLiteralExpression(parent) || !isServerOptions(parent, context) {
		return
	}
	if !isEffective(parent, method.Name().Text(), method, context.Checker) {
		return
	}
	if !secexposure.UnderNonProductionGuard(method) {
		checkFormatter(method, context)
	}
}

func checkShorthand(property *ast.Node, context *model.SecurityRuleContext) {
	parent := tsx.Parent(property)
	if !formatterOptions(property.Name().Text()) || !ast.IsObjectLiteralExpression(parent) {
		return
	}
	if !isEffective(parent, property.Name().Text(), property, context.Checker) {
		return
	}
	if isServerOptions(parent, context) && !secexposure.UnderNonProductionGuard(property) {
		checkFormatter(property.Name(), context)
	}
}

// checkProperty of graphql-error-options.ts.
func graphqlErrorOptionsCheckProperty(property *ast.Node, context *model.SecurityRuleContext) {
	parent := tsx.Parent(property)
	if !ast.IsIdentifier(property.Name()) || !ast.IsObjectLiteralExpression(parent) {
		return
	}
	name := property.Name().Text()
	value := unwrap(property.Initializer())
	isStackOption := name == stacktraceOption && secexposure.IsTrue(value)
	isMaskingOff := name == maskingOption && secexposure.IsFalse(value)
	if !isStackOption && !isMaskingOff && !formatterOptions(name) {
		return
	}
	if !isEffective(parent, name, property, context.Checker) {
		return
	}
	if !isServerOptions(parent, context) || secexposure.UnderNonProductionGuard(property) {
		return
	}
	if isStackOption {
		context.Report(property, graphqlErrorOptionsStackRuleId, graphqlErrorOptionsStackMessage, "", nil)
	} else if isMaskingOff {
		if projectUsesDatabase(context) {
			context.Report(property, graphqlErrorOptionsDatabaseRuleId, graphqlErrorOptionsDatabaseMessage, unmaskedReason, nil)
		}
	} else {
		checkFormatter(value, context)
	}
}
