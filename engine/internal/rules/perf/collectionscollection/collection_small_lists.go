// Port of lib/performance/collections/collection-small-lists.ts.
package collectionscollection

import (
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const smallConstantLimit = 32

// Property names that usually hold a whole query or API result rather than one record's children.
var resultListNames = map[string]bool{
	"body":      true,
	"data":      true,
	"docs":      true,
	"documents": true,
	"edges":     true,
	"entries":   true,
	"hits":      true,
	"items":     true,
	"list":      true,
	"nodes":     true,
	"records":   true,
	"response":  true,
	"results":   true,
	"rows":      true,
	"values":    true,
}

// The lookup and the iteration input are different parameters
// of one function. The iteration input may be nil.
func independentLookupInputs(context *rule.Context, receiver *ast.Node, input *ast.Node) bool {
	lookup := callsyntax.SkipOuterExpressions(receiver)
	if input == nil {
		return false
	}
	iteration := callsyntax.SkipOuterExpressions(input)
	if lookup.Kind != ast.KindIdentifier || iteration.Kind != ast.KindIdentifier {
		return false
	}
	lookupBinding := astkit.ValueDeclaration(lookup, context.Checker)
	iterationBinding := astkit.ValueDeclaration(iteration, context.Checker)
	return lookupBinding != nil &&
		iterationBinding != nil &&
		lookupBinding != iterationBinding &&
		lookupBinding.Kind == ast.KindParameter &&
		iterationBinding.Kind == ast.KindParameter &&
		tsx.Parent(lookupBinding) == tsx.Parent(iterationBinding)
}

func emptyFallback(expression *ast.Node) *ast.Node {
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsBinaryExpression(value) {
		return value
	}
	binary := value.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindQuestionQuestionToken && binary.OperatorToken.Kind != ast.KindBarBarToken {
		return value
	}
	fallback := callsyntax.SkipOuterExpressions(binary.Right)
	if ast.IsArrayLiteralExpression(fallback) && len(fallback.Elements()) == 0 {
		return callsyntax.SkipOuterExpressions(binary.Left)
	}
	return value
}

// Passing the table to Object.values counts as a use that unchangedConstant treats as a change, so
// check writes before that call instead.
func constObjectLiteralBefore(context *rule.Context, table, call *ast.Node) *ast.Node {
	identifier := callsyntax.SkipOuterExpressions(table)
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := collections.ResolvedSymbol(identifier, context.Checker)
	if symbol == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil {
		return nil
	}
	if !coresyntaxast.HasBitFlag(tsx.Parent(binding).Flags, ast.NodeFlagsConst) {
		return nil
	}
	scope := tsx.FindAncestor(binding, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if scope == nil {
		return nil
	}
	position := math.MaxInt
	if ast.GetSourceFileOfNode(scope) == ast.GetSourceFileOfNode(call) {
		position = call.Pos()
	}
	if collections.MayChangeBefore(symbol, scope, position, context.Checker) {
		return nil
	}
	literal := callsyntax.SkipOuterExpressions(binding.Initializer())
	if ast.IsObjectLiteralExpression(literal) {
		return literal
	}
	return nil
}

// A const array literal (local or module-level) or the keys and values of a const object
// literal, possibly through one const alias. unchangedConstant rejects bindings that are reassigned,
// mutated or handed to other code.
func isSmallConstantCollection(context *rule.Context, receiver *ast.Node, depth int) bool {
	value := callsyntax.SkipOuterExpressions(receiver)
	if ast.IsArrayLiteralExpression(value) {
		return len(value.Elements()) <= smallConstantLimit && !slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool { return ast.IsSpreadElement(tsx.Unreparse(element)) })
	}
	if ast.IsIdentifier(value) {
		if depth >= collections.MaxBoundDepth {
			return false
		}
		constant := collections.UnchangedConstant(value, context.Checker)
		return constant != nil && isSmallConstantCollection(context, constant.Binding.Initializer(), depth+1)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	table := collections.EnumeratedArgument(value, context.Checker)
	callee := tsx.Unreparse(value.Expression())
	if table == nil || !ast.IsPropertyAccessExpression(callee) || (callee.Name().Text() != "values" && callee.Name().Text() != "keys") {
		return false
	}
	literal := constObjectLiteralBefore(context, table, value)
	if literal == nil {
		return false
	}
	properties := literal.AsObjectLiteralExpression().Properties.Nodes
	return len(properties) <= smallConstantLimit && !slices.ContainsFunc(properties, ast.IsSpreadAssignment)
}

// `record.options.find(...)` or `const steps = run.state?.flow?.steps ?? []`: a list hanging off
// one non-list local value, not off `this` or a result container.
func isChildListOfOneRecord(context *rule.Context, receiver *ast.Node) bool {
	list := callsyntax.SkipOuterExpressions(receiver)
	if ast.IsIdentifier(list) {
		symbol := collections.ResolvedSymbol(list, context.Checker)
		if symbol == nil {
			return false
		}
		binding := symbol.ValueDeclaration
		if binding == nil || !ast.IsVariableDeclaration(binding) || !coresyntaxast.HasBitFlag(tsx.Parent(binding).Flags, ast.NodeFlagsConst) || binding.Initializer() == nil {
			return false
		}
		list = emptyFallback(binding.Initializer())
	}
	if !ast.IsPropertyAccessExpression(list) || resultListNames[list.Name().Text()] {
		return false
	}
	root := callsyntax.SkipOuterExpressions(list.Expression())
	for ast.IsPropertyAccessExpression(root) {
		root = callsyntax.SkipOuterExpressions(root.Expression())
	}
	return ast.IsIdentifier(root) && !collections.NativeCollection(root, collections.RepeatableCollections, context.Checker)
}

// `const picked = []; for (const row of list) if (...) picked.push(row.key)` (or `list.filter(...)`):
// the iterated values are a condition-selected subset of the very list being searched, so the lookup
// cost depends on how selective the condition is, which this scan cannot prove.
func isSelectionFromLookupList(context *rule.Context, receiver, iteration *ast.Node) bool {
	if iteration == nil || !ast.IsIdentifier(iteration) || !ast.IsIdentifier(receiver) {
		return false
	}
	selection := collections.ResolvedSymbol(iteration, context.Checker)
	lookup := collections.ResolvedSymbol(receiver, context.Checker)
	if selection == nil || lookup == nil {
		return false
	}
	declaration := selection.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	if !coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		return false
	}
	initializer := callsyntax.SkipOuterExpressions(declaration.Initializer())
	sameList := func(expression *ast.Node) bool {
		list := callsyntax.SkipOuterExpressions(expression)
		return ast.IsIdentifier(list) && collections.ResolvedSymbol(list, context.Checker) == lookup
	}
	if ast.IsCallExpression(initializer) {
		callee := tsx.Unreparse(initializer.Expression())
		if ast.IsPropertyAccessExpression(callee) {
			return callee.Name().Text() == "filter" && sameList(callee.Expression())
		}
	}
	if !ast.IsArrayLiteralExpression(initializer) || len(initializer.Elements()) > 0 {
		return false
	}
	pushes, otherUses := 0, 0
	scope := tsx.FindAncestor(declaration, ast.IsBlock)
	if scope == nil {
		return false
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node != declaration.Name() && collections.ResolvedSymbol(node, context.Checker) == selection {
			access := tsx.Parent(node)
			call := tsx.Parent(access)
			guardedLoop := tsx.FindAncestor(node, ast.IsForOfStatement)
			if ast.IsPropertyAccessExpression(access) &&
				tsx.Unreparse(access.Expression()) == node &&
				access.Name().Text() == "push" &&
				ast.IsCallExpression(call) &&
				guardedLoop != nil &&
				sameList(guardedLoop.Expression()) &&
				tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return ancestor == guardedLoop || ast.IsIfStatement(ancestor) }) != guardedLoop {
				pushes++
			} else {
				otherUses++
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return pushes > 0 && otherUses == 1
}

var previousFilterPattern = jsre.MustCompile(`^(?:prev|previous|old)$`, "")
var nextFilterPattern = jsre.MustCompile(`^(?:next|current|new)$`, "")

// Comparing previous and next filter state scales with the number of UI fields,
// even if the filtered data set itself is large.
func comparesUiFilters(context *rule.Context, receiver, iteration *ast.Node) bool {
	if !ast.IsIdentifier(receiver) || iteration == nil || !ast.IsIdentifier(iteration) {
		return false
	}
	if !previousFilterPattern.Test(receiver.Text()) || !nextFilterPattern.Test(iteration.Text()) {
		return false
	}
	if !independentLookupInputs(context, receiver, iteration) {
		return false
	}
	filterType := func(identifier *ast.Node) string {
		binding := astkit.ValueDeclaration(identifier, context.Checker)
		if binding == nil || !ast.IsParameterDeclaration(binding) {
			return ""
		}
		annotation := tsx.DeclaredType(binding)
		if annotation == nil || !ast.IsArrayTypeNode(annotation) {
			return ""
		}
		element := annotation.AsArrayTypeNode().ElementType
		if ast.IsTypeReferenceNode(element) && ast.IsIdentifier(element.AsTypeReferenceNode().TypeName) {
			return element.AsTypeReferenceNode().TypeName.Text()
		}
		return ""
	}
	previousType := filterType(receiver)
	return previousType != "" &&
		strings.HasSuffix(previousType, "Filter") &&
		previousType == filterType(iteration) &&
		sharedmisc.ClassifyExecutionContext(context.FS(), ast.GetSourceFileOfNode(receiver), nil).Runtime == sharedmisc.RuntimeBrowser
}
