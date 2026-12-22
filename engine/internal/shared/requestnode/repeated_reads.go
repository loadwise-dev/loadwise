// Port of lib/performance/datastores/repeated-reads.ts.
package requestnode

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type dynamoPointRead struct {
	packages []string
	client   string
	command  string
}

var dynamoPointReads = []dynamoPointRead{
	{packages: []string{"@aws-sdk/client-dynamodb"}, client: "DynamoDBClient", command: "GetItemCommand"},
	{packages: []string{"@aws-sdk/lib-dynamodb"}, client: "DynamoDBDocumentClient", command: "GetCommand"},
}

// DatastoreReadResult is the DatastoreRead interface, renamed because Go cannot give a type and a function the same
// exported name.
type DatastoreReadResult struct {
	Owner string
	// InValues is nil when undefined.
	InValues []*ast.Node
}

// DatastoreRead is datastoreRead; nil where TypeScript returns undefined.
func DatastoreRead(call *ast.Node, access *ast.Node, context *model.PerformanceRuleContext) *DatastoreReadResult {
	name := access.Name().Text()
	if name == "get" || name == "search" {
		owner, ok := SearchClientOwner(access, context)
		if !ok {
			return nil
		}
		return &DatastoreReadResult{Owner: owner}
	}
	if SupabaseReadSteps.Has(name) && queryloopsquery.ConsumesLazyQuery(call, context.Checker) {
		read := SupabaseRead(call, context)
		if read != nil {
			return &DatastoreReadResult{Owner: "Supabase", InValues: read.InValues}
		}
	}
	var first *ast.Node
	if argument := astkit.Argument(call, 0); argument != nil {
		first = skipOuterExpressions(argument)
	}
	if name != "send" || first == nil || !ast.IsNewExpression(first) {
		return nil
	}
	for _, pointRead := range dynamoPointReads {
		if isPackageType(context.Context, access.Expression(), pointRead.packages, []string{pointRead.client}) &&
			isPackageType(context.Context, first, pointRead.packages, []string{pointRead.command}) {
			return &DatastoreReadResult{Owner: "DynamoDB"}
		}
	}
	return nil
}

func projectionRoot(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(expression)
	for ast.IsPropertyAccessExpression(value) ||
		ast.IsElementAccessExpression(value) ||
		(ast.IsCallExpression(value) &&
			ast.IsPropertyAccessExpression(expressionOf(value)) &&
			expressionOf(value).Name().Text() == "at" &&
			collections.IsStandardArrayCall(value, typeChecker)) {
		next := value.Expression()
		if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(expressionOf(value)) {
			next = expressionOf(value).Expression()
		}
		value = skipOuterExpressions(next)
	}
	return value
}

func declarationOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	parent := tsx.Parent(identifier)
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func readsBinding(node *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsIdentifier(node) {
		parent := tsx.Parent(node)
		if (ast.IsPropertyAssignment(parent) || ast.IsPropertyAccessExpression(parent)) && parent.Name() == node {
			return false
		}
		return declarationOf(node, typeChecker) == declaration
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return readsBinding(child, declaration, typeChecker)
	})
}

func reusedCursor(assignment *ast.Node, call *ast.Node, loop *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(assignment)
	if !ast.IsBinaryExpression(value) ||
		value.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		!ast.IsIdentifier(value.AsBinaryExpression().Left) {
		return nil
	}
	declaration := declarationOf(value.AsBinaryExpression().Left, typeChecker)
	if declaration == nil || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(loop) || declaration.Pos() >= loop.Pos() {
		return nil
	}
	for _, argument := range tsx.Arguments(call) {
		if readsBinding(argument, declaration, typeChecker) {
			return value.AsBinaryExpression().Right
		}
	}
	return nil
}

func hasCursorUpdate(call *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		return false
	}
	statement := tsx.FindAncestor(awaited, ast.IsStatement)
	if statement == nil {
		return false
	}
	if ast.IsExpressionStatement(statement) {
		update := reusedCursor(statement.Expression(), call, loop, typeChecker)
		return update != nil && projectionRoot(update, typeChecker) == awaited
	}
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) || tsx.Parent(statement).Parent != loop {
		return false
	}
	var result *ast.Node
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		initializer := declaration.Initializer()
		if initializer != nil && projectionRoot(initializer, typeChecker) == awaited {
			result = declaration
			break
		}
	}
	if result == nil || !ast.IsIdentifier(result.Name()) {
		return false
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	for _, next := range siblings[slices.Index(siblings, statement)+1:] {
		if !ast.IsExpressionStatement(next) {
			continue
		}
		update := reusedCursor(next.Expression(), call, loop, typeChecker)
		var value *ast.Node
		if update != nil {
			value = projectionRoot(update, typeChecker)
		}
		if value != nil && ast.IsIdentifier(value) && declarationOf(value, typeChecker) == result {
			return true
		}
	}
	return false
}

// SkipsDatastoreRead is skipsDatastoreRead.
func SkipsDatastoreRead(call *ast.Node, read DatastoreReadResult, typeChecker *checker.Checker) bool {
	owner := collections.FindRepeatOwner(call, typeChecker)
	if owner == nil {
		return false
	}
	for _, values := range read.InValues {
		if queryloopsquery.IsBatchCollection(values, owner, typeChecker, 0) {
			return true
		}
	}
	return !ast.IsFunctionLike(owner) && hasCursorUpdate(call, owner, typeChecker)
}
