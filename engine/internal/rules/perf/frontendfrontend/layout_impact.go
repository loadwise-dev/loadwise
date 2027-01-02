package frontendfrontend

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var positioningStyles = jskit.NewSet("top", "bottom", "left", "right", "width", "height")

// Restrict the proof to adjacent operations on the iteration variable. A search
// that repeatedly fits one probe element cannot generally batch its reads.
func measuresAfterPositioning(loop, read *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(loop) || !ast.IsBlock(loop.Statement()) || !ast.IsPropertyAccessExpression(read) {
		return false
	}
	iteration := loop.AsForInOrOfStatement()
	list := iteration.Initializer
	if iteration.AwaitModifier != nil || ast.IsArrayLiteralExpression(iteration.Expression) ||
		!ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	bindings := list.AsVariableDeclarationList().Declarations.Nodes
	if len(bindings) != 1 || !ast.IsIdentifier(bindings[0].Name()) {
		return false
	}
	element := bindings[0].Name().Text()
	if nameOf(read.Expression()) != element || (read.Name().Text() != "offsetHeight" && read.Name().Text() != "offsetWidth") {
		return false
	}
	body := tsx.Statements(loop.Statement())
	// A trailing break or return can limit the loop to a single measurement.
	if len(body) != 2 || !ast.IsExpressionStatement(body[0]) || !ast.IsExpressionStatement(body[1]) {
		return false
	}
	write, update := body[0].Expression(), body[1].Expression()
	if !ast.IsBinaryExpression(write) || !isDomWrite(write, typeChecker) || !ast.IsBinaryExpression(update) {
		return false
	}
	target := write.AsBinaryExpression().Left
	if !ast.IsPropertyAccessExpression(target) || !positioningStyles.Has(target.Name().Text()) || isPureLiteralSetup(write.AsBinaryExpression().Right) {
		return false
	}
	style := target.Expression()
	if !ast.IsPropertyAccessExpression(style) || style.Name().Text() != "style" || nameOf(style.Expression()) != element {
		return false
	}
	accumulator := update.AsBinaryExpression()
	if !ast.IsIdentifier(accumulator.Left) || accumulator.OperatorToken.Kind != ast.KindPlusEqualsToken {
		return false
	}
	value := accumulator.Right
	return (value == read || (ast.IsBinaryExpression(value) && value.AsBinaryExpression().Left == read)) &&
		!hasAwait(loop.Statement()) && collections.ArraySizeBound(iteration.Expression, typeChecker, 0, false) > 1
}

// Follow only a fresh, local query and an immediate forEach. Nested handlers
// and deferred or conditional measurements don't establish a full sweep.
func listenerMeasuresMatches(handler *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsBlock(handler.Body()) {
		return false
	}
	var matches string
	for _, statement := range tsx.Statements(handler.Body()) {
		if hasAwait(statement) {
			return false
		}
		if binding := variable(statement, true); binding != nil && domMethodReceiver(binding.value, "querySelectorAll", typeChecker) != nil {
			matches = binding.name
		}
		if matches == "" || !ast.IsExpressionStatement(statement) {
			continue
		}
		call := statement.Expression()
		if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || nameOf(call.Expression().Expression()) != matches {
			continue
		}
		parts := forEachScan(call, typeChecker)
		if len(parts) != 1 || !ast.IsBlock(parts[0]) || len(tsx.Statements(parts[0])) == 0 {
			continue
		}
		callback := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
		parameters := tsx.Parameters(callback)
		first := variable(tsx.Statements(parts[0])[0], true)
		if len(parameters) == 0 || first == nil {
			continue
		}
		receiver := domMethodReceiver(first.value, "getBoundingClientRect", typeChecker)
		if receiver != nil && ast.IsIdentifier(receiver) && nameOf(parameters[0].Name()) == receiver.Text() {
			return true
		}
	}
	return false
}

func domMethodReceiver(value *ast.Node, method string, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(value) {
		return nil
	}
	callee := value.Expression()
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != method ||
		!collections.DeclaredInDomLibrary(collections.DomSymbolOf(callee, typeChecker)) {
		return nil
	}
	return callee.Expression()
}
