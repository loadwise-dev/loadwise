package ormormloop

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A Pick of a factory's return type gives us a method signature but not its implementation.
// Follow only a direct delegation to an object factory, and require a consumed Knex read.
func pickedKnexRead(call, receiver *ast.Node, typeChecker *checker.Checker) bool {
	binding := astkit.ValueDeclaration(receiver, typeChecker)
	if binding == nil || !ast.IsBindingElement(binding) || binding.Initializer() != nil {
		return false
	}
	key, ok := coresyntaxast.BindingElementKey(binding)
	parameter := binding.Parent.Parent
	if !ok || !ast.IsParameterDeclaration(parameter) || parameter.Initializer() != nil {
		return false
	}
	field := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(parameter), key)
	if field == nil || field.ValueDeclaration == nil {
		return false
	}
	delegation := pickedDelegation(tsx.DeclaredType(field.ValueDeclaration), typeChecker)
	if delegation == nil || !ast.IsCallExpression(delegation) {
		return false
	}
	builder := perfanalysis.InitializerOf(delegation.Expression(), typeChecker)
	object := factoryResult(builder, typeChecker)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return false
	}
	method := pickedMethod(object, builder, delegation, typeChecker)
	return method != nil && ast.IsArrowFunction(method) && knexFirst(method, call, typeChecker)
}

func utilityArguments(node *ast.Node, name string, typeChecker *checker.Checker) []*ast.Node {
	if node == nil || !ast.IsTypeReferenceNode(node) {
		return nil
	}
	identifier := node.AsTypeReferenceNode().TypeName
	if !ast.IsIdentifier(identifier) || identifier.Text() != name {
		return nil
	}
	declarations := perfanalysis.SymbolDeclarations(identifier, typeChecker)
	if len(declarations) != 1 || !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declarations[0])) {
		return nil
	}
	return node.TypeArguments()
}

func pickedDelegation(pick *ast.Node, typeChecker *checker.Checker) *ast.Node {
	args := utilityArguments(pick, "Pick", typeChecker)
	if len(args) != 2 || !ast.IsLiteralTypeNode(args[1]) {
		return nil
	}
	if name, _ := perfanalysis.StringValue(args[1].AsLiteralTypeNode().Literal); name != "findOne" {
		return nil
	}
	result := args[0]
	if ast.IsTypeReferenceNode(result) && len(result.TypeArguments()) == 0 {
		declarations := perfanalysis.SymbolDeclarations(result.AsTypeReferenceNode().TypeName, typeChecker)
		if len(declarations) == 1 && ast.IsTypeAliasDeclaration(declarations[0]) {
			result = declarations[0].AsTypeAliasDeclaration().Type
		}
	}
	returnType := utilityArguments(result, "ReturnType", typeChecker)
	if len(returnType) != 1 || !ast.IsTypeQueryNode(returnType[0]) {
		return nil
	}
	factory := perfanalysis.InitializerOf(returnType[0].AsTypeQueryNode().ExprName, typeChecker)
	return factoryResult(factory, typeChecker)
}

func factoryResult(factory *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if factory == nil || !ast.IsArrowFunction(factory) || !IsProjectFunction(factory) {
		return nil
	}
	body := factory.Body()
	if !ast.IsBlock(body) {
		return ast.SkipOuterExpressions(body, ast.OEKAll)
	}
	statements := tsx.Statements(body)
	if len(statements) != 1 && !(len(statements) == 2 && ast.IsVariableStatement(statements[0])) {
		return nil
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil {
		return nil
	}
	result := ast.SkipOuterExpressions(last.Expression(), ast.OEKAll)
	if ast.IsIdentifier(result) {
		return perfanalysis.InitializerOf(result, typeChecker)
	}
	return result
}

func pickedMethod(object, factory, invocation *ast.Node, typeChecker *checker.Checker) *ast.Node {
	// A later computed key or spread can replace the method.
	for _, property := range slices.Backward(object.Properties()) {
		if ast.IsSpreadAssignment(property) && omittedParameter(property.Expression(), factory, invocation, typeChecker) {
			continue
		}
		name, known := astkit.PropertyKey(property)
		if !known {
			return nil
		}
		if name == "findOne" {
			return perfanalysis.DeclarationInitializer(property)
		}
	}
	return nil
}

// An omitted optional parameter cannot replace the method via a trailing spread or supply a transaction.
func omittedParameter(value, function, call *ast.Node, typeChecker *checker.Checker) bool {
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	if ast.IsBinaryExpression(value) {
		expression := value.AsBinaryExpression()
		if expression.OperatorToken.Kind != ast.KindBarBarToken || !ast.IsObjectLiteralExpression(expression.Right) || len(expression.Right.Properties()) != 0 {
			return false
		}
		value = expression.Left
	}
	parameter := astkit.ValueDeclaration(value, typeChecker)
	return parameter != nil && slices.Index(function.Parameters(), parameter) >= len(call.Arguments()) &&
		parameter.Initializer() == nil && parameter.AsParameterDeclaration().DotDotDotToken == nil &&
		!slices.ContainsFunc(call.Arguments(), ast.IsSpreadElement)
}

// An early cache hit, nested callback or conditional branch can avoid the read.
func leadingExpression(body *ast.Node) *ast.Node {
	if !ast.IsBlock(body) {
		return body
	}
	statements := tsx.Statements(body)
	if len(statements) > 0 && ast.IsTryStatement(statements[0]) {
		statements = tsx.Statements(statements[0].AsTryStatement().TryBlock)
	}
	if len(statements) == 0 {
		return nil
	}
	if ast.IsReturnStatement(statements[0]) {
		return statements[0].Expression()
	}
	if ast.IsVariableStatement(statements[0]) {
		list := statements[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList()
		if len(list.Declarations.Nodes) != 0 {
			return list.Declarations.Nodes[0].Initializer()
		}
	}
	return nil
}

func knexFirst(method, call *ast.Node, typeChecker *checker.Checker) bool {
	read := leadingExpression(method.Body())
	if read == nil || !ast.IsAwaitExpression(read) {
		return false
	}
	expression := read.Expression()
	for _, name := range []string{"first", "where"} {
		if !coresyntaxast.IsMemberCall(expression) || expression.Expression().Name().Text() != name {
			return false
		}
		expression = expression.Expression().Expression()
	}
	if !ast.IsCallExpression(expression) {
		return false
	}
	connection := ast.SkipOuterExpressions(expression.Expression(), ast.OEKAll)
	if ast.IsBinaryExpression(connection) {
		fallback := connection.AsBinaryExpression()
		if fallback.OperatorToken.Kind != ast.KindBarBarToken || !omittedParameter(fallback.Left, method, call, typeChecker) {
			return false
		}
		connection = fallback.Right
	}
	if coresyntaxast.IsMemberCall(connection) {
		connection = connection.Expression().Expression()
	}
	annotation := collections.DeclaredTypeNode(astkit.ValueDeclaration(connection, typeChecker))
	if annotation == nil || !ast.IsTypeReferenceNode(annotation) || !ast.IsIdentifier(annotation.AsTypeReferenceNode().TypeName) {
		return false
	}
	identifier := annotation.AsTypeReferenceNode().TypeName
	// A project can augment an uninstalled module. Resolve the local import alias instead of its missing target.
	alias := typeChecker.ResolveName(identifier.Text(), identifier, ast.SymbolFlagsAlias|ast.SymbolFlagsType, true)
	if alias == nil || len(alias.Declarations) != 1 || !ast.IsImportSpecifier(alias.Declarations[0]) {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(alias.Declarations[0].Name(), typeChecker, nil)
	return binding != nil && binding.Module == "knex" && binding.Exported != nil && *binding.Exported == "Knex"
}
