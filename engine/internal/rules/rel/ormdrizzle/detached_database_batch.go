package ormdrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The ordinary fan-out proof already established an unbounded database source.
// Require an unconsumed aggregate and a direct per-row write on the same delegate.
func detachedDatabaseBatch(call, input, rows, mapper *ast.Node, context *rule.Context) bool {
	if !ast.IsExpressionStatement(tsx.Parent(call)) || !ast.IsPropertyAccessExpression(call.Expression()) ||
		!ast.IsCallExpression(input) || !ast.IsPropertyAccessExpression(input.Expression()) || call.Expression().Name().Text() != "all" ||
		len(tsx.Arguments(call)) != 1 || tsx.Arguments(call)[0] != input || !ast.IsIdentifier(rows) ||
		input.Expression().Name().Text() != "map" || input.QuestionDotToken() != nil || input.Expression().QuestionDotToken() != nil ||
		!ast.IsArrowFunction(mapper) || !coresyntaxast.IsAsyncFunction(mapper) ||
		len(tsx.Parameters(mapper)) != 1 || !ast.IsBlock(mapper.Body()) {
		return false
	}
	source := requestsql.SingleUseConstSource(rows, context.Checker)
	if source == nil || !ast.IsAwaitExpression(source) || coresyntaxast.EnclosingFunction(source) != coresyntaxast.EnclosingFunction(call) {
		return false
	}
	query := source.Expression()
	delegate := batchDelegate(query, "findMany", context)
	if delegate == nil || !openBatchQuery(query) {
		return false
	}
	for owner := tsx.Parent(call); owner != nil; owner = tsx.Parent(owner) {
		if ast.IsCallExpression(owner) && ast.IsPropertyAccessExpression(owner.Expression()) && owner.Expression().Name().Text() == "$transaction" {
			return false
		}
	}
	statements := tsx.Statements(mapper.Body())
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) || !ast.IsAwaitExpression(statements[0].Expression()) {
		return false
	}
	write := statements[0].Expression().Expression()
	target := batchDelegate(write, "update", context)
	if target == nil || target.Name().Text() != delegate.Name().Text() || len(tsx.Arguments(write)) != 1 {
		return false
	}
	client := requestsql.ValueSymbol(delegate.Expression(), context.Checker)
	if client == nil || client != requestsql.ValueSymbol(target.Expression(), context.Checker) {
		return false
	}
	where := optionProperty(tsx.Arguments(write)[0], "where")
	parameter := tsx.Parameters(mapper)[0].Name()
	if where == nil || !ast.IsObjectLiteralExpression(where) || len(where.Properties()) != 1 || !ast.IsIdentifier(parameter) {
		return false
	}
	field := where.Properties()[0]
	if !ast.IsPropertyAssignment(field) || !ast.IsPropertyAccessExpression(field.Initializer()) {
		return false
	}
	value := field.Initializer()
	return ast.IsIdentifier(value.Expression()) && value.Expression().Text() == parameter.Text() &&
		ast.IsIdentifier(field.Name()) && field.Name().Text() == value.Name().Text()
}

func batchDelegate(call *ast.Node, method string, context *rule.Context) *ast.Node {
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || call.QuestionDotToken() != nil {
		return nil
	}
	access := call.Expression()
	delegate := access.Expression()
	if access.Name().Text() != method || access.QuestionDotToken() != nil || !ast.IsPropertyAccessExpression(delegate) ||
		delegate.QuestionDotToken() != nil || !ast.IsIdentifier(delegate.Expression()) {
		return nil
	}
	switch delegate.Expression().Text() {
	case "tx", "trx", "transaction":
		return nil
	}
	if _, ok := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker); !ok {
		return nil
	}
	return delegate
}

// Equality on an unknown unique key or a finite list of keys can bound the
// result. Only accept no filter or a single range, text or JSON path filter.
func openBatchQuery(query *ast.Node) bool {
	args := tsx.Arguments(query)
	if len(args) == 0 {
		return true
	}
	if len(args) != 1 || !ast.IsObjectLiteralExpression(args[0]) {
		return false
	}
	for _, property := range args[0].Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) {
			return false
		}
		switch property.Name().Text() {
		case "select", "include":
		case "where":
			if !openBatchFilter(property.Initializer()) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func openBatchFilter(where *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(where) || len(where.Properties()) != 1 {
		return false
	}
	field := where.Properties()[0]
	if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) || !ast.IsObjectLiteralExpression(field.Initializer()) {
		return false
	}
	filter := field.Initializer()
	switch len(filter.Properties()) {
	case 1:
		operator := filter.Properties()[0]
		if !ast.IsPropertyAssignment(operator) || !ast.IsIdentifier(operator.Name()) {
			return false
		}
		switch operator.Name().Text() {
		case "lt", "lte", "gt", "gte", "contains", "startsWith", "endsWith":
			return true
		}
	case 2:
		path := optionProperty(filter, "path")
		return path != nil && ast.IsArrayLiteralExpression(path) && len(path.Elements()) > 0 && optionProperty(filter, "equals") != nil
	}
	return false
}
