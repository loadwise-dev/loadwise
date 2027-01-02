package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// CheckCollectionAssignment already verified the native concat receiver and
// its single assignment inside this iteration. Check its lifetime too: an alias
// acquired before the loop could mutate the seed from inside a callback.
func mappedArrayConcat(target, result, owner *ast.Node, symbol *ast.Symbol, context *rule.Context) bool {
	if !ast.IsCallExpression(result) || !ast.IsPropertyAccessExpression(result.Expression()) || len(tsx.Arguments(result)) != 1 {
		return false
	}
	mapped := tsx.Arguments(result)[0]
	if !ast.IsCallExpression(mapped) || ast.IsOptionalChain(mapped) || !ast.IsPropertyAccessExpression(mapped.Expression()) ||
		mapped.Expression().Name().Text() != "map" {
		return false
	}
	typeChecker := context.Checker
	if ast.IsForOfStatement(owner) {
		return groupedArrayConcat(target, mapped, owner, context) &&
			isolatedConcat(target, result, owner, symbol.ValueDeclaration, typeChecker)
	}
	if !ast.IsArrowFunction(owner) || collections.SyncCallback(owner) == nil || len(tsx.Parameters(owner)) != 1 {
		return false
	}
	iteration := tsx.Parent(owner)
	if !ast.IsCallExpression(iteration) || !ast.IsPropertyAccessExpression(iteration.Expression()) ||
		iteration.Expression().Name().Text() != "forEach" || !ast.IsExpressionStatement(iteration.Parent) {
		return false
	}
	statement := target.Parent.Parent
	if !ast.IsExpressionStatement(statement) || statement.Parent != owner.Body() ||
		requestsql.ContainsMatchingNode(owner.Body(), ast.IsReturnStatement, true) {
		return false
	}
	if !isolatedConcat(target, result, iteration, symbol.ValueDeclaration, typeChecker) {
		return false
	}
	records := iteration.Expression().Expression()
	if values := collections.EnumeratedArgument(records, typeChecker); values != nil && records.Expression().Name().Text() == "values" {
		records = values
	}
	if !ast.IsIdentifier(records) || !collections.IsArrayType(typeChecker.GetTypeAtLocation(records), typeChecker) ||
		collections.ArraySizeBound(records, typeChecker, 0, true) <= collections.SmallLiteralLimit ||
		ormprisma.CollectionProvenance(records, context).Size == collectionanalysis.CollectionSizeBounded {
		return false
	}
	if source := astkit.ValueDeclaration(records, typeChecker); source != nil && (ast.IsVariableDeclaration(source) || ast.IsParameterDeclaration(source)) &&
		source.Initializer() != nil && collections.ArraySizeBound(source.Initializer(), typeChecker, 0, true) <= collections.SmallLiteralLimit {
		return false
	}
	if !collections.IsStandardArrayCall(mapped, typeChecker) {
		return false
	}
	field := mapped.Expression().Expression()
	if !collections.IsArrayType(typeChecker.GetTypeAtLocation(field), typeChecker) {
		return false
	}
	row := tsx.Parameters(owner)[0]
	if row.Initializer() != nil {
		return false
	}
	if ast.IsPropertyAccessExpression(field) && refersToParameter(field.Expression(), row, typeChecker) {
		return !collections.MayChange(typeChecker.GetSymbolAtLocation(row.Name()), owner.Body(), typeChecker)
	}
	if !ast.IsIdentifier(field) || !ast.IsObjectBindingPattern(row.Name()) {
		return false
	}
	element := astkit.ValueDeclaration(field, typeChecker)
	return element != nil && ast.IsBindingElement(element) && element.Parent == row.Name() && element.Initializer() == nil &&
		!collections.MayChange(typeChecker.GetSymbolAtLocation(field), owner.Body(), typeChecker)
}

func validConcatSeed(binding, iteration, block *ast.Node, typeChecker *checker.Checker) bool {
	seed := ast.SkipOuterExpressions(binding.Initializer(), ast.OEKAll)
	empty := ast.IsArrayLiteralExpression(seed) && len(seed.Elements()) == 0
	if !ast.IsForOfStatement(iteration) {
		return empty && iteration.Parent.Parent == block
	}
	if !ast.IsIdentifier(binding.Name()) || binding.Parent.Flags&ast.NodeFlagsLet == 0 {
		return false
	}
	// The grouped loop can run under a length guard on the initial projection.
	loopBlock := iteration.Parent
	guarded := ast.IsBlock(loopBlock) && ast.IsIfStatement(loopBlock.Parent) && loopBlock.Parent.Parent == block
	if loopBlock != block && !guarded {
		return false
	}
	return empty || (ast.IsCallExpression(seed) && ast.IsPropertyAccessExpression(seed.Expression()) &&
		!ast.IsOptionalChain(seed) && arrayMethod(seed, "map", typeChecker))
}

func isolatedConcat(target, result, iteration, binding *ast.Node, typeChecker *checker.Checker) bool {
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil || binding.End() > iteration.Pos() {
		return false
	}
	block := binding.Parent.Parent.Parent
	if !ast.IsBlock(block) || !validConcatSeed(binding, iteration, block, typeChecker) {
		return false
	}
	grouped := ast.IsForOfStatement(iteration)
	receiver := result.Expression().Expression()
	for _, reference := range coresyntaxast.ReferencesOf(binding.Name(), block, typeChecker) {
		if reference == target || reference == receiver {
			continue
		}
		// Comparing the mapped seed length with the input length cannot expose the seed.
		if access := reference.Parent; grouped && ast.IsPropertyAccessExpression(access) &&
			access.Expression() == reference && access.Name().Text() == "length" && ast.IsBinaryExpression(access.Parent) &&
			access.Parent.AsBinaryExpression().OperatorToken.Kind == ast.KindLessThanToken {
			continue
		}
		if reference.End() <= iteration.End() {
			return false
		}
		// A hoisted helper declared later can still clear the accumulator during iteration.
		if helper := tsx.FindAncestor(reference, ast.IsFunctionDeclaration); helper != nil && helper.Pos() >= iteration.End() {
			return false
		}
	}
	return true
}

// Lodash emits only nonempty groups. Mapping the entry value preserves
// that length even when the package's declaration files are unavailable.
func groupedArrayConcat(target, mapped, owner *ast.Node, context *rule.Context) bool {
	loop := owner.AsForInOrOfStatement()
	statement := target.Parent.Parent
	if !onlyLoopStatement(loop.Statement, statement) || !ast.IsExpressionStatement(statement) || len(tsx.Arguments(mapped)) != 1 {
		return false
	}
	pair := collections.ElementBinding(owner)
	if pair == nil || !ast.IsArrayBindingPattern(pair) || len(pair.Elements()) != 2 || loop.Initializer.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	group := pair.Elements()[1]
	typeChecker := context.Checker
	if !ast.IsBindingElement(group) || group.Initializer() != nil || group.AsBindingElement().DotDotDotToken != nil ||
		!ast.IsIdentifier(group.Name()) || !refersToParameter(mapped.Expression().Expression(), group, typeChecker) ||
		len(coresyntaxast.ReferencesOf(group.Name(), owner, typeChecker)) != 1 {
		return false
	}
	groups := collections.EnumeratedArgument(loop.Expression, typeChecker)
	if groups == nil || !ast.IsIdentifier(groups) || loop.Expression.Expression().Name().Text() != "entries" {
		return false
	}
	declaration := astkit.ValueDeclaration(groups, typeChecker)
	return declaration != nil && ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) &&
		coresyntaxast.IsImmutableVariable(declaration) && declaration.Parent.Parent.Parent == owner.Parent &&
		declaration.End() <= owner.Pos() && len(coresyntaxast.ReferencesOf(declaration.Name(), owner.Parent, typeChecker)) == 1 &&
		dynamicArrayGroups(declaration.Initializer(), context)
}

func dynamicArrayGroups(call *ast.Node, context *rule.Context) bool {
	if call == nil || !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 2 || ast.IsOptionalChain(call) {
		return false
	}
	typeChecker := context.Checker
	imported := coresyntaxast.ResolveImportedBinding(call.Expression(), typeChecker, nil)
	if imported == nil || imported.Exported == nil || *imported.Exported != "groupBy" ||
		(imported.Module != "lodash" && imported.Module != "lodash-es") {
		return false
	}
	rows, selector := tsx.Arguments(call)[0], tsx.Arguments(call)[1]
	key := groupField(selector, context)
	if key == "" || smallKeyDomain(selector.Body(), typeChecker) {
		return false
	}
	if ast.IsCallExpression(rows) {
		if !truthyFieldFilter(rows, key, context) {
			return false
		}
		rows = rows.Expression().Expression()
	}
	if !ast.IsIdentifier(rows) {
		return false
	}
	source := astkit.ValueDeclaration(rows, typeChecker)
	if source == nil || !dynamicGroupingSource(source, key, context) || !stableGroupingRows(rows, source, call, typeChecker) {
		return false
	}
	array := typeChecker.GetTypeAtLocation(rows)
	return collections.IsArrayType(array, typeChecker) && dynamicGroupKey(arrayElement(array, typeChecker), key, typeChecker) &&
		collections.ArraySizeBound(rows, typeChecker, 0, true) > collections.SmallLiteralLimit &&
		ormprisma.CollectionProvenance(rows, context).Size != collectionanalysis.CollectionSizeBounded
}

// A replacement or an escaped alias can narrow a string key to one group.
// The groupBy call itself receives the unfiltered array in the direct form.
func stableGroupingRows(rows, source, call *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(source, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	symbol := typeChecker.GetSymbolAtLocation(rows)
	if scope == nil || symbol == nil || ast.GetSourceFileOfNode(source) != ast.GetSourceFileOfNode(call) {
		return false
	}
	return !collections.MayChangeBefore(symbol, scope, call.Pos(), typeChecker) &&
		!collections.WrittenBindings(scope, typeChecker).Aliases.Has(rows.Text())
}

// Read the field on the source array even when groupBy has no declarations.
// Object keys can all coerce to "[object Object]" and literal unions are bounded.
func dynamicGroupKey(row *checker.Type, key string, typeChecker *checker.Checker) bool {
	if row == nil {
		return false
	}
	field := typeChecker.GetPropertyOfType(typeChecker.GetNonNullableType(row), key)
	if field == nil {
		return false
	}
	flags := typeChecker.GetNonNullableType(typeChecker.GetTypeOfSymbol(field)).Flags()
	return flags == checker.TypeFlagsString || flags == checker.TypeFlagsNumber
}

func groupField(selector *ast.Node, context *rule.Context) string {
	if !ast.IsArrowFunction(selector) || collections.SyncCallback(selector) == nil || len(tsx.Parameters(selector)) != 1 ||
		!ast.IsPropertyAccessExpression(selector.Body()) || !refersToParameter(selector.Body().Expression(), tsx.Parameters(selector)[0], context.Checker) {
		return ""
	}
	return selector.Body().Name().Text()
}

func truthyFieldFilter(call *ast.Node, key string, context *rule.Context) bool {
	return ast.IsCallExpression(call) && !ast.IsOptionalChain(call) && ast.IsPropertyAccessExpression(call.Expression()) &&
		call.Expression().Name().Text() == "filter" && len(tsx.Arguments(call)) == 1 &&
		groupField(tsx.Arguments(call)[0], context) == key && collections.IsStandardArrayCall(call, context.Checker)
}

// Keep fixed arrays and aliases of single-key selections out of the proof.
// Accept a projection when it simply extracts the same field it filtered.
func dynamicGroupingSource(source *ast.Node, key string, context *rule.Context) bool {
	if ast.IsParameterDeclaration(source) {
		return source.Initializer() == nil
	}
	if !ast.IsVariableDeclaration(source) || !coresyntaxast.IsImmutableVariable(source) || source.Initializer() == nil {
		return false
	}
	projection := ast.SkipOuterExpressions(source.Initializer(), ast.OEKAll)
	if !ast.IsCallExpression(projection) || !ast.IsPropertyAccessExpression(projection.Expression()) ||
		projection.Expression().Name().Text() != "map" || len(tsx.Arguments(projection)) != 1 ||
		!collections.IsStandardArrayCall(projection, context.Checker) {
		return false
	}
	mapper := tsx.Arguments(projection)[0]
	field := groupField(mapper, context)
	filter := projection.Expression().Expression()
	if field == "" || !truthyFieldFilter(filter, field, context) ||
		!ast.IsPropertyAccessExpression(ast.SkipOuterExpressions(filter.Expression().Expression(), ast.OEKAll)) {
		return false
	}
	// An assertion on the mapped array can widen a fixed key. Check the
	// projected value itself, before any assertion or result annotation.
	return tsx.DeclaredType(tsx.Parameters(mapper)[0]) == nil &&
		dynamicGroupKey(context.Checker.GetTypeAtLocation(mapper.Body()), key, context.Checker)
}
