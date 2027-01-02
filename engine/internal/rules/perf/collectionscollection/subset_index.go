package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A reference to a loop-local binding doesn't establish growth. A constant
// slot, mask or remainder can repeatedly overwrite the same few positions.
func subsetRowIndex(index, loop *ast.Node, typeChecker *checker.Checker) bool {
	index = sharedmisc.UnwrapExpression(index)
	if ast.IsIdentifier(index) {
		if initial := sharedmisc.ConstInitializer(index, typeChecker); initial != nil {
			index = initial
		}
	}
	key := index
	if ast.IsCallExpression(index) {
		if len(tsx.Arguments(index)) != 1 || !ast.IsIdentifier(index.Expression()) || ast.IsOptionalChain(index) {
			return false
		}
		key = sharedmisc.UnwrapExpression(tsx.Arguments(index)[0])
		if !coresyntaxast.IsUnshadowedGlobal(index.Expression(), "Number", typeChecker) &&
			!assignsMapPosition(index.Expression(), loop, typeChecker) {
			return false
		}
	} else if typeChecker.GetTypeAtLocation(index).Flags()&checker.TypeFlagsNumberLike == 0 {
		return false
	}
	if smallKeyDomain(key, typeChecker) {
		return false
	}
	root := key
	if ast.IsPropertyAccessExpression(root) {
		root = root.Expression()
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	item := collections.ElementBinding(loop)
	binding := astkit.ValueDeclaration(root, typeChecker)
	if binding == nil || item == nil ||
		!(ast.IsVariableDeclaration(binding) && binding.Name() == item || ast.IsBindingElement(binding) && binding.Parent == item) {
		return false
	}
	writes := collections.WrittenBindings(loop, typeChecker)
	symbol := typeChecker.GetSymbolAtLocation(root)
	return !writes.Reassigned.Has(symbol) && !writes.Mutated.Has(symbol)
}

// An interning helper assigns the current Map size to each new key. Repeated
// keys reuse their slot, but the number of distinct slots follows the input.
func assignsMapPosition(name, loop *ast.Node, typeChecker *checker.Checker) bool {
	fn := sharedmisc.ConstInitializer(name, typeChecker)
	// A helper created inside the loop may capture a fresh table each time.
	// Async helpers produce a Promise, which coerces to the same property key.
	if fn == nil || !ast.IsArrowFunction(fn) || coresyntaxast.IsAsyncFunction(fn) ||
		fn.End() > loop.Pos() || !ast.IsBlock(fn.Body()) || len(tsx.Parameters(fn)) != 1 {
		return false
	}
	body := tsx.Statements(fn.Body())
	if len(body) != 3 || !ast.IsVariableStatement(body[0]) || !ast.IsIfStatement(body[1]) || !ast.IsReturnStatement(body[2]) {
		return false
	}
	declarations := body[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	branch := body[1].AsIfStatement()
	if len(declarations) != 1 || !ast.IsBlock(branch.ThenStatement) || branch.ElseStatement != nil || body[2].Expression() == nil {
		return false
	}
	slot := declarations[0]
	if !ast.IsBinaryExpression(branch.Expression) || !refersToParameter(body[2].Expression(), slot, typeChecker) {
		return false
	}
	condition := branch.Expression.AsBinaryExpression()
	if condition.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !refersToParameter(condition.Left, slot, typeChecker) ||
		!coresyntaxast.IsUnshadowedGlobal(condition.Right, "undefined", typeChecker) {
		return false
	}
	key := tsx.Parameters(fn)[0]
	table := positionMap(slot.Initializer(), key, fn, typeChecker)
	return table != nil && updatesMapPosition(branch.ThenStatement, table, key, slot, typeChecker)
}

func positionMap(get, key, fn *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if get == nil || !ast.IsCallExpression(get) || !ast.IsPropertyAccessExpression(get.Expression()) || get.Expression().Name().Text() != "get" ||
		len(tsx.Arguments(get)) != 1 || !refersToParameter(tsx.Arguments(get)[0], key, typeChecker) {
		return nil
	}
	table := get.Expression().Expression()
	if !ast.IsIdentifier(table) {
		return nil
	}
	// The table must predate the helper so each invocation shares it.
	mapSeed := sharedmisc.ConstInitializer(table, typeChecker)
	if mapSeed == nil || !ast.IsNewExpression(mapSeed) || mapSeed.End() > fn.Pos() || !ast.IsVariableDeclaration(mapSeed.Parent) ||
		!coresyntaxast.IsUnshadowedGlobal(mapSeed.Expression(), "Map", typeChecker) || len(tsx.Arguments(mapSeed)) != 0 {
		return nil
	}
	// Any other use could empty or alias the map between records.
	if len(coresyntaxast.ReferencesOf(mapSeed.Parent.Name(), ast.GetSourceFileOfNode(mapSeed).AsNode(), typeChecker)) != 3 {
		return nil
	}
	return table
}

func updatesMapPosition(block, table, key, slot *ast.Node, typeChecker *checker.Checker) bool {
	updates := tsx.Statements(block)
	if len(updates) != 2 || !ast.IsExpressionStatement(updates[0]) || !ast.IsExpressionStatement(updates[1]) ||
		!ast.IsBinaryExpression(updates[0].Expression()) || !ast.IsCallExpression(updates[1].Expression()) {
		return false
	}
	write, set := updates[0].Expression().AsBinaryExpression(), updates[1].Expression()
	member := func(node *ast.Node, method string) bool {
		return ast.IsPropertyAccessExpression(node) && node.Name().Text() == method && collections.SameBinding(node.Expression(), table, typeChecker)
	}
	return write.OperatorToken.Kind == ast.KindEqualsToken && refersToParameter(write.Left, slot, typeChecker) &&
		member(write.Right, "size") && member(set.Expression(), "set") && len(tsx.Arguments(set)) == 2 &&
		refersToParameter(tsx.Arguments(set)[0], key, typeChecker) && refersToParameter(tsx.Arguments(set)[1], slot, typeChecker)
}
