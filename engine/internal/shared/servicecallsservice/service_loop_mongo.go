// Port of lib/performance/query-loops/service-loop-mongo.ts.
package servicecallsservice

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isMongoExport(expression *ast.Node, name string, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ImportedMember(expression, typeChecker)
	return binding != nil && binding.Module == "mongodb" && binding.Exported != nil && *binding.Exported == name
}

func isMongoConnect(node *ast.Node, typeChecker *checker.Checker) bool {
	if node == nil || !ast.IsCallExpression(node) {
		return false
	}
	callee := tsx.Unreparse(node.Expression())
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "connect" &&
		isMongoExport(tsx.Unreparse(callee.Expression()), "MongoClient", typeChecker)
}

func mongoClientValue(value *ast.Node, typeChecker *checker.Checker) bool {
	source := immutableReceiver(value, typeChecker)
	if ast.IsNewExpression(source) {
		return isMongoExport(tsx.Unreparse(source.Expression()), "MongoClient", typeChecker)
	}
	return ast.IsAwaitExpression(source) &&
		isMongoConnect(ast.SkipOuterExpressions(source.Expression(), ast.OEKAll), typeChecker)
}

func hasMongoDbOrigin(expression *ast.Node, typeChecker *checker.Checker) bool {
	source := immutableReceiver(expression, typeChecker)
	if ast.IsCallExpression(source) && ast.IsPropertyAccessExpression(tsx.Unreparse(source.Expression())) {
		callee := tsx.Unreparse(source.Expression())
		return callee.Name().Text() == "db" && mongoClientValue(tsx.Unreparse(callee.Expression()), typeChecker)
	}
	if !ast.IsIdentifier(source) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(source)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	declaredType := collections.DeclaredTypeNode(declaration)
	if declaredType != nil &&
		ast.IsTypeReferenceNode(declaredType) &&
		ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) &&
		isMongoExport(declaredType.AsTypeReferenceNode().TypeName, "Db", typeChecker) {
		return true
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) {
		return false
	}
	owner := tsx.Parent(declaration)
	writes := collections.WrittenBindings(owner, typeChecker)
	if writes.Reassigned.Has(symbol) || writes.Mutated.Has(symbol) {
		return false
	}
	// The legacy callback supplies the connected Db. The collection call distinguishes it from newer clients.
	parameters := tsx.Parameters(owner)
	if len(parameters) < 2 || parameters[1] != declaration || !isMongoConnect(tsx.Parent(owner), typeChecker) {
		return false
	}
	arguments := tsx.Arguments(tsx.Parent(owner))
	return len(arguments) > 0 && tsx.Unreparse(arguments[len(arguments)-1]) == owner
}

func sourceMongoCollectionDb(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	collection := immutableReceiver(receiver, typeChecker)
	if !ast.IsCallExpression(collection) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(collection.Expression())) ||
		ast.IsOptionalChain(collection) {
		return nil
	}
	callee := tsx.Unreparse(collection.Expression())
	arguments := tsx.Arguments(collection)
	if callee.Name().Text() == "collection" &&
		len(arguments) == 1 &&
		ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

// Constructing a cursor is lazy. Only a collection operation or toArray on a known cursor runs a query.
func ProvenSourceMongoOperation(access *ast.Node, checker *checker.Checker) bool {
	method := access.Name().Text()
	if !reportcontextunit.MongodbOperations.Has(method) {
		return false
	}
	receiver := tsx.Unreparse(access.Expression())
	if method == "toArray" {
		cursor := immutableReceiver(receiver, checker)
		if !ast.IsCallExpression(cursor) || !ast.IsPropertyAccessExpression(tsx.Unreparse(cursor.Expression())) {
			return false
		}
		cursorCallee := tsx.Unreparse(cursor.Expression())
		if cursorCallee.Name().Text() != "find" && cursorCallee.Name().Text() != "aggregate" {
			return false
		}
		receiver = tsx.Unreparse(cursorCallee.Expression())
	}
	db := sourceMongoCollectionDb(receiver, checker)
	return db != nil && hasMongoDbOrigin(db, checker)
}
