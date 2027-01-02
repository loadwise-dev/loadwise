package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Only unconditional lookups at the start of the comparison establish that both
// sides are searched on each comparison. Reading a field of the result is fine.
func sortLookup(statement *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if list.Flags&ast.NodeFlagsConst == 0 || len(declarations) != 1 || declarations[0].Initializer() == nil {
		return nil
	}
	value := ast.SkipOuterExpressions(declarations[0].Initializer(), ast.OEKAll)
	for ast.IsPropertyAccessExpression(value) {
		value = ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	}
	if !ast.IsCallExpression(value) || ast.IsOptionalChain(value) || !ast.IsPropertyAccessExpression(value.Expression()) ||
		value.Expression().Name().Text() != "find" {
		return nil
	}
	return value
}

func matchingSortKeys(left, right *ast.Node, parameters []*ast.Node, context *rule.Context) bool {
	first, second := findKeySides(left), findKeySides(right)
	if first == nil || second == nil || first.Path != second.Path {
		return false
	}
	leftKey, rightKey := first.Probe, second.Probe
	for ast.IsPropertyAccessExpression(leftKey) && ast.IsPropertyAccessExpression(rightKey) {
		if leftKey.Name().Text() != rightKey.Name().Text() || (leftKey.QuestionDotToken() == nil) != (rightKey.QuestionDotToken() == nil) {
			return false
		}
		leftKey, rightKey = leftKey.Expression(), rightKey.Expression()
	}
	if !ast.IsIdentifier(leftKey) || !ast.IsIdentifier(rightKey) {
		return false
	}
	firstBinding, secondBinding := keyBinding(context, leftKey), keyBinding(context, rightKey)
	return (firstBinding == parameters[0] && secondBinding == parameters[1]) ||
		(firstBinding == parameters[1] && secondBinding == parameters[0])
}

// Sorting the direct result of map couples the number of comparisons to the
// size of the searched array. Exclude other uses that can resize or alias it.
func pairedSortLookups(call, owner, sorting *ast.Node, context *rule.Context) bool {
	parameters := tsx.Parameters(owner)
	if len(parameters) != 2 || !ast.IsBlock(owner.Body()) || len(tsx.Arguments(sorting)) != 1 || ast.IsOptionalChain(sorting) {
		return false
	}
	statements := tsx.Statements(owner.Body())
	if len(statements) < 2 {
		return false
	}
	left, right := sortLookup(statements[0]), sortLookup(statements[1])
	if left == nil || right == nil || (left != call && right != call) || !matchingSortKeys(left, right, parameters, context) {
		return false
	}
	mapping := sharedmisc.SingleUseConstValue(sorting.Expression().Expression(), context.Checker, nil)
	if mapping == nil || !ast.IsCallExpression(mapping) || ast.IsOptionalChain(mapping) ||
		!ast.IsPropertyAccessExpression(mapping.Expression()) || mapping.Expression().Name().Text() != "map" ||
		len(tsx.Arguments(mapping)) != 1 {
		return false
	}
	project := collections.SyncCallback(tsx.Arguments(mapping)[0])
	if project == nil || len(tsx.Parameters(project)) != 1 {
		return false
	}
	source := mapping.Expression().Expression()
	if !ast.IsIdentifier(source) || startsAsShortList(source, context.Checker) ||
		!context.Checker.IsArrayType(context.Checker.GetTypeAtLocation(source)) ||
		!collections.IsStandardArrayCall(mapping, context.Checker) || !collections.IsStandardArrayCall(sorting, context.Checker) {
		return false
	}
	return onlySortUses(source, left, right, context)
}

func onlySortUses(source, left, right *ast.Node, context *rule.Context) bool {
	binding := keyBinding(context, source)
	if binding == nil || (!ast.IsVariableDeclaration(binding) && !ast.IsParameterDeclaration(binding)) ||
		!ast.IsIdentifier(binding.Name()) || ast.GetSourceFileOfNode(binding) != context.File ||
		ast.GetCombinedModifierFlags(binding)&ast.ModifierFlagsExport != 0 {
		return false
	}
	if ast.IsVariableDeclaration(binding) {
		initial := sharedmisc.ConstInitializer(source, context.Checker)
		if initial == nil || (!ast.IsCallExpression(initial) && !ast.IsAwaitExpression(initial)) {
			return false
		}
	}
	for _, lookup := range []*ast.Node{left, right} {
		receiver := lookup.Expression().Expression()
		if !ast.IsIdentifier(receiver) || keyBinding(context, receiver) != binding || !collections.IsStandardArrayCall(lookup, context.Checker) ||
			len(tsx.Parameters(ast.SkipOuterExpressions(tsx.Arguments(lookup)[0], ast.OEKAll))) != 1 {
			return false
		}
	}
	symbol := sharedmisc.SymbolOf(source, context.Checker)
	uses, _ := sharedmisc.ScopeIdentifiers(context.Checker, context.File.AsNode()).Get(source.Text())
	for _, use := range uses {
		if use != binding.Name() && use != source && use != left.Expression().Expression() && use != right.Expression().Expression() &&
			sharedmisc.ReferenceSymbol(use, context.Checker) == symbol {
			return false
		}
	}
	return true
}
