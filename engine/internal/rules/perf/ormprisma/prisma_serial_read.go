package ormprisma

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func serialPrismaRowRead(query prismaLoopQuery, domain LoopDomain, context *rule.Context) bool {
	owner := query.owner
	if query.prisma8 || !readOperation(query.operation) || owner == nil || !ast.IsForOfStatement(owner) ||
		!ast.IsAwaitExpression(tsx.Parent(query.call)) || ast.IsOptionalChain(query.call) ||
		tsx.FindAncestor(query.call, ast.IsFunctionLike) != tsx.FindAncestor(owner, ast.IsFunctionLike) {
		return false
	}
	loop := owner.AsForInOrOfStatement()
	included := query.operation == "findMany" && ast.IsPropertyAccessExpression(loop.Expression)
	if !included && domain.Provenance.Source != "database" {
		return false
	}
	row := collections.ElementBinding(owner)
	if row == nil || !ast.IsIdentifier(row) || loop.Initializer.Flags&ast.NodeFlagsConst == 0 ||
		len(tsx.Arguments(query.call)) != 1 || !hasOnlyOptions(query.call, "where", "select") {
		return false
	}
	where := collections.ReadProperty(tsx.Unreparse(tsx.Arguments(query.call)[0]), "where")
	if where == nil || !ast.IsObjectLiteralExpression(where) {
		return false
	}
	for _, field := range where.Properties() {
		if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) {
			continue
		}
		value := field.Initializer()
		if ast.IsPropertyAccessExpression(value) && !ast.IsOptionalChain(value) &&
			collections.SameBinding(value.Expression(), row, context.Checker) &&
			collections.ReadProperty(where, field.Name().Text()) == value {
			if included {
				return len(where.Properties()) == 1 && includedListRead(query, loop.Expression, field.Name().Text(), value.Name().Text(), context)
			}
			return multiplePrismaRows(loop.Expression, value.Name().Text(), context)
		}
	}
	return false
}

// A single-use result cannot have been shortened or replaced through another reference.
func multiplePrismaRows(expression *ast.Node, key string, context *rule.Context) bool {
	rows := sharedmisc.SingleUseConstValue(expression, context.Checker, nil)
	if rows == nil || !ast.IsAwaitExpression(rows) {
		return false
	}
	call := tsx.Unreparse(rows.Expression())
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || !projectsField(call, key) {
		return false
	}
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "findMany" {
		return false
	}
	var where *ast.Node
	if arguments := tsx.Arguments(call); len(arguments) != 0 {
		where = collections.ReadProperty(tsx.Unreparse(arguments[0]), "where")
	}
	var fields []string
	if where != nil {
		if !ast.IsObjectLiteralExpression(where) {
			return false
		}
		for _, field := range where.Properties() {
			if !simpleRowFilter(field) {
				return false
			}
			fields = append(fields, field.Name().Text())
		}
	}
	modelName, ok := PrismaModelName(prismaFileSystem(context), access.Name(), context.Checker)
	return ok && modelAllowsMultipleRows(context, modelName, fields)
}

// Nested filters can restrict the result to a short list of keys.
func simpleRowFilter(field *ast.Node) bool {
	if ast.IsShorthandPropertyAssignment(field) {
		return ast.IsIdentifier(field.Name())
	}
	if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) {
		return false
	}
	value := field.Initializer()
	return ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) || ast.IsLiteralExpression(value)
}
