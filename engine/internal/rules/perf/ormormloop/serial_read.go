package ormormloop

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Require a plain filter and optional projection. A spread can override the
// filter or add a limit, query cache or lock.
func plainReadFilter(call *ast.Node) *ast.Node {
	args := tsx.Arguments(call)
	if len(args) != 1 || !ast.IsObjectLiteralExpression(args[0]) || ast.IsOptionalChain(call) {
		return nil
	}
	var where *ast.Node
	for _, option := range args[0].Properties() {
		if !ast.IsPropertyAssignment(option) || !ast.IsIdentifier(option.Name()) {
			return nil
		}
		switch option.Name().Text() {
		case "where":
			if where != nil || !ast.IsObjectLiteralExpression(option.Initializer()) {
				return nil
			}
			where = option.Initializer()
		case "select", "attributes":
		default:
			return nil
		}
	}
	if where == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, field := range where.Properties() {
		if !(ast.IsPropertyAssignment(field) || ast.IsShorthandPropertyAssignment(field)) ||
			!ast.IsIdentifier(field.Name()) || seen[field.Name().Text()] {
			return nil
		}
		seen[field.Name().Text()] = true
	}
	return where
}

func arrayParameter(input, use, owner *ast.Node, context *rule.Context) bool {
	symbol := rowParameter(input, owner, context)
	if symbol == nil {
		return false
	}
	parameter := symbol.ValueDeclaration
	return parameter.Type() != nil && ast.IsArrayTypeNode(parameter.Type()) &&
		stableRows(symbol, use, owner, context)
}

func rowParameter(input, owner *ast.Node, context *rule.Context) *ast.Symbol {
	symbol := context.Checker.GetSymbolAtLocation(input)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) ||
		tsx.Parent(symbol.ValueDeclaration) != owner {
		return nil
	}
	return symbol
}

func stableRows(symbol *ast.Symbol, use, owner *ast.Node, context *rule.Context) bool {
	return symbol != nil && !collections.MayChangeBefore(symbol, owner, use.Pos(), context.Checker) &&
		!collections.WrittenBindings(owner, context.Checker).Aliases.Has(symbol.ValueDeclaration.Name().Text())
}

// Follow a repository.find({where: {id: In(ids)}}) back to the caller's
// list. A tuple, literal list or single-key lookup does not prove growth.
func queriedRows(input, owner *ast.Node, context *rule.Context) bool {
	rows := collections.UnchangedConstant(input, context.Checker)
	if rows == nil || rows.Scope != owner || !ast.IsAwaitExpression(rows.Binding.Initializer()) ||
		collections.WrittenBindings(owner, context.Checker).Aliases.Has(input.Text()) {
		return false
	}
	call := rows.Binding.Initializer().Expression()
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) ||
		call.Expression().Name().Text() != "find" || ast.IsOptionalChain(call.Expression()) {
		return false
	}
	access := call.Expression()
	where := plainReadFilter(call)
	if where == nil || resolveOrmOwner(access, access, access.Name(), context).owner != "TypeORM" {
		return false
	}
	var keys *ast.Node
	for _, field := range where.Properties() {
		if ast.IsShorthandPropertyAssignment(field) && field.Name().Text() != "id" {
			continue
		}
		if !ast.IsPropertyAssignment(field) || field.Name().Text() != "id" {
			return false
		}
		keys = field.Initializer()
	}
	if keys == nil || !ast.IsCallExpression(keys) || !ast.IsIdentifier(keys.Expression()) || len(tsx.Arguments(keys)) != 1 {
		return false
	}
	operator := relcore.TypeormImportOf(keys.Expression(), context.Checker)
	ids := tsx.Arguments(keys)[0]
	return operator != nil && (*operator == "In" || *operator == "Any") && ast.IsIdentifier(ids) && arrayParameter(ids, keys, owner, context)
}

// Only a plain table lookup can be combined by key. A row-dependent
// table, extra predicate, lock or transaction step requires review.
func serialKnexLookup(call, loop, owner *ast.Node, context *rule.Context) bool {
	steps := chainCalls(call)
	if len(steps) != 4 || len(tsx.Arguments(call)) != 0 {
		return false
	}
	for _, step := range steps {
		if ast.IsOptionalChain(step) || ast.IsOptionalChain(step.Expression()) {
			return false
		}
	}
	where, _ := stepName(steps[1])
	projection, _ := stepName(steps[2])
	filter, columns := tsx.Arguments(steps[1]), tsx.Arguments(steps[2])
	if where != "where" || projection != "select" || len(columns) == 0 || !allSimpleColumns(columns) ||
		len(filter) != 2 || !ast.IsStringLiteralLike(filter[0]) || filter[0].Text() != "id" {
		return false
	}
	key := filter[1]
	if !ast.IsPropertyAccessExpression(key) || ast.IsOptionalChain(key) || !ast.IsIdentifier(key.Expression()) ||
		!tableFromIteration(key, loop, context.Checker) {
		return false
	}
	base := steps[3]
	if !isPackageType(context, base.Expression(), knexPackages, []string{"Knex"}) && relcore.ConsumedKnexLoopOperation(call, context) == nil {
		return false
	}
	if literalTable(base) {
		return true
	}
	args := tsx.Arguments(base)
	if len(args) != 1 || !ast.IsPropertyAccessExpression(args[0]) || !ast.IsIdentifier(args[0].Expression()) {
		return false
	}
	model := context.Checker.GetSymbolAtLocation(args[0].Expression())
	return model != nil && model.ValueDeclaration != nil && ast.IsParameterDeclaration(model.ValueDeclaration) &&
		tsx.Parent(model.ValueDeclaration) == owner && !collections.MayChangeBefore(model, owner, loop.Pos(), context.Checker)
}

// Only count exits that precede the loop in the same block. A later cap
// still matters after an earlier guard skipped singleton groups.
func rowCountGuards(input, loop *ast.Node, context *rule.Context) (atMostOne, skipsSingletons bool) {
	body := tsx.Parent(loop)
	if !ast.IsBlock(body) {
		return false, false
	}
	for _, statement := range tsx.Statements(body) {
		if statement == loop {
			break
		}
		if !ast.IsIfStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
			continue
		}
		test := statement.Expression().AsBinaryExpression()
		if !ast.IsNumericLiteral(test.Right) ||
			!ast.IsPropertyAccessExpression(test.Left) || test.Left.Name().Text() != "length" ||
			!collections.SameBinding(test.Left.Expression(), input, context.Checker) {
			continue
		}
		exit := statement.AsIfStatement().ThenStatement
		if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
			exit = tsx.Statements(exit)[0]
		}
		if !ast.IsReturnStatement(exit) && !ast.IsThrowStatement(exit) && !ast.IsContinueStatement(exit) && !ast.IsBreakStatement(exit) {
			continue
		}
		operator, limit := test.OperatorToken.Kind, test.Right.Text()
		notEqual := operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
		if limit == "1" && (operator == ast.KindGreaterThanToken || notEqual) ||
			limit == "2" && operator == ast.KindGreaterThanEqualsToken {
			return true, false
		}
		if operator == ast.KindLessThanEqualsToken && limit == "1" && ast.IsContinueStatement(exit) {
			skipsSingletons = true
		}
	}
	return false, skipsSingletons
}

func multipleRowGroup(input, loop, owner *ast.Node, context *rule.Context) bool {
	outer := tsx.Parent(tsx.Parent(loop))
	if !ast.IsForOfStatement(outer) || !tableFromIteration(input, outer, context.Checker) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(input)
	return symbol != nil && !collections.MayChangeBefore(symbol, owner, loop.Pos(), context.Checker) &&
		!collections.WrittenBindings(owner, context.Checker).Aliases.Has(input.Text())
}

// The reads in one literal overlap, but the next row still waits for this group.
func awaitedPrimaryRead(call *ast.Node, context *rule.Context) bool {
	list := tsx.Parent(call)
	if !ast.IsArrayLiteralExpression(list) || len(tsx.Arguments(call)) != 1 || ast.IsOptionalChain(call) {
		return false
	}
	group := tsx.Parent(list)
	if !ast.IsCallExpression(group) || ast.IsOptionalChain(group) || !ast.IsAwaitExpression(tsx.Parent(group)) ||
		len(tsx.Arguments(group)) != 1 || tsx.Arguments(group)[0] != list {
		return false
	}
	callee := group.Expression()
	return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "all" &&
		coresyntaxast.IsUnshadowedGlobal(callee.Expression(), "Promise", context.Checker)
}

func serialORMRead(call *ast.Node, family, method string, context *rule.Context) bool {
	if !ast.IsPropertyAccessExpression(call.Expression()) || ast.IsOptionalChain(call.Expression()) {
		return false
	}
	grouped := family == "Sequelize" && method == "findByPk" && awaitedPrimaryRead(call, context)
	direct := family == "TypeORM" && method == "findOne" || family == "Sequelize" && method == "findAll" || family == "Knex" && method == "first"
	if !grouped && (!direct || !ast.IsAwaitExpression(tsx.Parent(call))) {
		return false
	}
	loop := collections.FindRepeatOwner(call, context.Checker)
	if loop == nil || !ast.IsForOfStatement(loop) || !ast.IsVariableDeclarationList(loop.Initializer()) ||
		loop.Initializer().Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	owner := tsx.FindAncestor(loop, ast.IsFunctionLike)
	input := loop.AsForInOrOfStatement().Expression
	if !ast.IsIdentifier(input) || owner == nil || owner != tsx.FindAncestor(call, ast.IsFunctionLike) {
		return false
	}
	atMostOne, skipsSingletons := rowCountGuards(input, loop, context)
	if atMostOne {
		return false
	}
	if grouped {
		key := tsx.Arguments(call)[0]
		// Sequelize resolves nullish primary keys without querying the database.
		return context.Program != nil && context.Program.Options != nil && context.StrictNullChecks() &&
			ast.IsPropertyAccessExpression(key) && !ast.IsOptionalChain(key) && ast.IsIdentifier(key.Expression()) &&
			strings.HasSuffix(key.Name().Text(), "Id") && tableFromIteration(key, loop, context.Checker) &&
			context.Checker.GetTypeAtLocation(key).Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) != 0 &&
			context.Checker.IsArrayType(context.Checker.GetTypeAtLocation(input)) &&
			stableRows(rowParameter(input, owner, context), input, owner, context) &&
			perfanalysis.HasInheritedSequelizePrimaryRead(call.Expression().Expression(), context.Checker)
	}
	if family == "Knex" {
		return serialKnexLookup(call, loop, owner, context) &&
			(arrayParameter(input, input, owner, context) || skipsSingletons && multipleRowGroup(input, loop, owner, context))
	}
	where := plainReadFilter(call)
	if where == nil {
		return false
	}
	// Match either a parent id against the row's foreign key or child rows
	// against the parent's id. Reject overrides and unrelated predicates.
	matched := false
	for _, field := range where.Properties() {
		if ast.IsShorthandPropertyAssignment(field) && field.Name().Text() != "id" {
			continue
		}
		if !ast.IsPropertyAssignment(field) {
			return false
		}
		value := field.Initializer()
		if !ast.IsPropertyAccessExpression(value) || !ast.IsIdentifier(value.Expression()) || ast.IsOptionalChain(value) ||
			!tableFromIteration(value, loop, context.Checker) {
			return false
		}
		column, key := field.Name().Text(), value.Name().Text()
		if column == "id" && strings.HasSuffix(key, "Id") || strings.HasSuffix(column, "Id") && key == "id" {
			matched = true
		}
	}
	if !matched {
		return false
	}
	if family == "Sequelize" {
		return arrayParameter(input, input, owner, context)
	}
	return queriedRows(input, owner, context)
}
