// Port of lib/performance/analysis/collection-additions.ts.
// The syntax around a collection that changes its size after declaration: loops and iteration callbacks
// that repeat a statement, and the pushes, assignments and hand-offs that fill a local collection.
package collectionanalysis

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var iterationCallbackMethods = map[string]bool{
	"forEach":   true,
	"map":       true,
	"flatMap":   true,
	"filter":    true,
	"reduce":    true,
	"some":      true,
	"every":     true,
	"find":      true,
	"findIndex": true,
}

var mutatingMethods = map[string]bool{"push": true, "unshift": true, "splice": true}

// What a repeat walks: a collection, or the trip count of a counting loop over small literals.
// Expression is set for a collection; otherwise TripCount holds the trip count (TS `Expression | number`).
type RepeatDomain struct {
	Expression *ast.Node
	TripCount  float64
}

// IsTripCount reports whether the domain is the TS `number` variant.
func (domain RepeatDomain) IsTripCount() bool {
	return domain.Expression == nil
}

func skipOuter(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// The `.length` read of a collection, also as `items.length - 1` when counting down from the last index.
func lengthReceiver(expression *ast.Node, allowLastIndex bool) *ast.Node {
	var value *ast.Node
	if expression != nil {
		value = skipOuter(expression)
	}
	if allowLastIndex && value != nil && ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindMinusToken && ast.IsNumericLiteral(skipOuter(binary.Right)) {
			value = skipOuter(binary.Left)
		}
	}
	if value != nil && ast.IsPropertyAccessExpression(value) && value.Name().Text() == "length" {
		return value.Expression()
	}
	return nil
}

// +1 for `i++` or `i += 2`, -1 for `i--` or `i -= 1`; ok is false for any other update of the counter.
func counterDirection(incrementor *ast.Node, counter string) (direction int, ok bool) {
	if incrementor == nil {
		return 0, false
	}
	step := skipOuter(incrementor)
	if ast.IsPrefixUnaryExpression(step) || ast.IsPostfixUnaryExpression(step) {
		var operand *ast.Node
		var operator ast.Kind
		if ast.IsPrefixUnaryExpression(step) {
			operand, operator = step.AsPrefixUnaryExpression().Operand, step.AsPrefixUnaryExpression().Operator
		} else {
			operand, operator = step.AsPostfixUnaryExpression().Operand, step.AsPostfixUnaryExpression().Operator
		}
		if !ast.IsIdentifier(operand) || operand.Text() != counter {
			return 0, false
		}
		if operator == ast.KindPlusPlusToken {
			return 1, true
		}
		if operator == ast.KindMinusMinusToken {
			return -1, true
		}
		return 0, false
	}
	if !ast.IsBinaryExpression(step) {
		return 0, false
	}
	binary := step.AsBinaryExpression()
	if !ast.IsIdentifier(binary.Left) || binary.Left.Text() != counter {
		return 0, false
	}
	amount, found := SmallLiteralValue(binary.Right)
	if !found || amount == 0 || !ast.IsNumericLiteral(skipOuter(binary.Right)) {
		return 0, false
	}
	if binary.OperatorToken.Kind == ast.KindPlusEqualsToken {
		return 1, true
	}
	if binary.OperatorToken.Kind == ast.KindMinusEqualsToken {
		return -1, true
	}
	return 0, false
}

func isUpwardLimit(kind ast.Kind) bool {
	return kind == ast.KindLessThanToken || kind == ast.KindLessThanEqualsToken
}

func isDownwardLimit(kind ast.Kind) bool {
	return kind == ast.KindGreaterThanToken || kind == ast.KindGreaterThanEqualsToken
}

func isInclusiveLimit(kind ast.Kind) bool {
	return kind == ast.KindLessThanEqualsToken || kind == ast.KindGreaterThanEqualsToken
}

// What a counting `for` loop walks, from its counter's start, comparison and direction together:
// `for (let i = 0; i < items.length; i++)` and `for (let i = items.length - 1; i >= 0; i--)` walk `items`,
// `for (let i = 0; i < 5; i++)` runs 5 times. ok is false when the trip count cannot be established.
func forLoopIterable(loop *ast.Node) (domain RepeatDomain, ok bool) {
	forStatement := loop.AsForStatement()
	if forStatement.Initializer == nil || !ast.IsVariableDeclarationList(forStatement.Initializer) {
		return RepeatDomain{}, false
	}
	declarations := forStatement.Initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) {
		return RepeatDomain{}, false
	}
	counterDeclaration := declarations[0]
	counter := counterDeclaration.Name().Text()
	if forStatement.Condition == nil {
		return RepeatDomain{}, false
	}
	condition := skipOuter(forStatement.Condition)
	if !ast.IsBinaryExpression(condition) {
		return RepeatDomain{}, false
	}
	conditionExpression := condition.AsBinaryExpression()
	left := skipOuter(conditionExpression.Left)
	if !ast.IsIdentifier(left) || left.Text() != counter {
		return RepeatDomain{}, false
	}
	operator := conditionExpression.OperatorToken.Kind
	direction, hasDirection := counterDirection(forStatement.Incrementor, counter)
	inclusive := 0
	if isInclusiveLimit(operator) {
		inclusive = 1
	}
	start := counterDeclaration.Initializer()
	if hasDirection && direction == 1 && isUpwardLimit(operator) {
		if walked := lengthReceiver(conditionExpression.Right, false); walked != nil {
			return RepeatDomain{Expression: walked}, true
		}
		low, _ := SmallLiteralValue(start)
		high, _ := SmallLiteralValue(conditionExpression.Right)
		return tripCount(start, conditionExpression.Right, low, high, inclusive)
	}
	if hasDirection && direction == -1 && isDownwardLimit(operator) {
		if walked := lengthReceiver(start, true); walked != nil {
			return RepeatDomain{Expression: walked}, true
		}
		low, _ := SmallLiteralValue(conditionExpression.Right)
		high, _ := SmallLiteralValue(start)
		return tripCount(conditionExpression.Right, start, low, high, inclusive)
	}
	return RepeatDomain{}, false
}

// The iterations between two plain non-negative numeric literals, `low` up to `high`. The caller passes the
// values SmallLiteralValue read from the nodes; a node without one makes the trip count unknown.
func tripCount(lowNode *ast.Node, highNode *ast.Node, low float64, high float64, inclusive int) (RepeatDomain, bool) {
	isPlain := func(node *ast.Node) bool { return node != nil && ast.IsNumericLiteral(skipOuter(node)) }
	_, lowKnown := SmallLiteralValue(lowNode)
	_, highKnown := SmallLiteralValue(highNode)
	if !lowKnown || !highKnown || !isPlain(lowNode) || !isPlain(highNode) {
		return RepeatDomain{}, false
	}
	return RepeatDomain{TripCount: math.Max(0, high-low+float64(inclusive))}, true
}

// The loops and iteration callbacks between `node` and `boundary` that repeat it, as the collections they walk
// or the trip counts of counting loops. ok is false where TS returns undefined.
func EnclosingIterables(node *ast.Node, boundary *ast.Node) (iterables []RepeatDomain, ok bool) {
	iterables = []RepeatDomain{}
	for current := node; tsx.Parent(current) != nil && current != boundary; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if (ast.IsForOfStatement(parent) || ast.IsForInStatement(parent)) && current == parent.AsForInOrOfStatement().Statement {
			iterables = append(iterables, RepeatDomain{Expression: parent.AsForInOrOfStatement().Expression})
		} else if ast.IsForStatement(parent) && current == parent.AsForStatement().Statement {
			iterable, found := forLoopIterable(parent)
			if !found {
				return nil, false
			}
			iterables = append(iterables, iterable)
		} else if ast.IsWhileStatement(parent) || ast.IsDoStatement(parent) {
			return nil, false
		} else if ast.IsFunctionLike(current) {
			// A named function, route handler or event listener may run any number of times, so only an
			// inline iteration callback has a known repeat count.
			var callee *ast.Node
			if ast.IsCallExpression(parent) && isArgumentOf(current, parent) {
				callee = parent.Expression()
			}
			if callee == nil || !ast.IsPropertyAccessExpression(callee) || !iterationCallbackMethods[callee.Name().Text()] {
				return nil, false
			}
			iterables = append(iterables, RepeatDomain{Expression: callee.Expression()})
		}
	}
	return iterables, true
}

// isArgumentOf is `call.arguments.some((argument) => argument === node)`.
func isArgumentOf(node *ast.Node, call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if tsx.Unreparse(argument) == node {
			return true
		}
	}
	return false
}

func IsIterationCallback(fn *ast.Node) bool {
	call := tsx.Parent(fn)
	return ast.IsCallExpression(call) &&
		isArgumentOf(fn, call) &&
		ast.IsPropertyAccessExpression(call.Expression()) &&
		iterationCallbackMethods[call.Expression().Name().Text()]
}

// The mutating call or assignment node, or nil.
func IsMutationOf(reference *ast.Node) *ast.Node {
	parent := tsx.Parent(reference)
	if ast.IsPropertyAccessExpression(parent) &&
		tsx.Unreparse(parent.Expression()) == reference &&
		mutatingMethods[parent.Name().Text()] &&
		ast.IsCallExpression(tsx.Parent(parent)) {
		return tsx.Parent(parent)
	}
	if ast.IsElementAccessExpression(parent) &&
		tsx.Unreparse(parent.Expression()) == reference &&
		ast.IsBinaryExpression(tsx.Parent(parent)) &&
		tsx.Unreparse(tsx.Parent(parent).AsBinaryExpression().Left) == parent &&
		tsx.Parent(parent).AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return tsx.Parent(parent)
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		if tsx.Unreparse(binary.Left) == reference &&
			binary.OperatorToken.Kind >= ast.KindFirstAssignment &&
			binary.OperatorToken.Kind <= ast.KindLastAssignment {
			return parent
		}
	}
	return nil
}

func ReferencesIn(scope *ast.Node, declaration *ast.Node, trace *Trace) []*ast.Node {
	if !ast.IsIdentifier(declaration.Name()) {
		return []*ast.Node{}
	}
	name := declaration.Name().Text()
	references := []*ast.Node{}
	tsx.ForEachDescendant(scope, func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == name && node != declaration.Name() {
			if symbol := SymbolOf(node, trace); symbol != nil && symbol.ValueDeclaration == declaration {
				references = append(references, node)
			}
		}
	})
	return references
}

// Library and ambient functions such as `Promise.all` or `console.log` read their arguments; a
// project function, or one that cannot be resolved, may fill them.
func isDeclaredOnly(callee *ast.Node, trace *Trace) bool {
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	symbol := SymbolOf(name, trace)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			continue
		}
		if isDeclarationNode(declaration) && ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsAmbient != 0 {
			continue
		}
		return false
	}
	return true
}

// Symbols list their declarations as plain nodes; only a module symbol lists a source file, which has no modifiers.
func isDeclarationNode(node *ast.Node) bool {
	return !ast.IsSourceFile(node)
}

// A reference that hands the collection itself to other code, which may fill it: an argument of a
// project call such as `collect(ids, rows)`, or an alias such as `const list = ids` or `{ ids }`.
// An array literal element is a read: `[a, b]` is mostly returned or iterated, rarely filled.
func Escapes(reference *ast.Node, trace *Trace) bool {
	parent := tsx.Parent(reference)
	if ast.IsCallExpression(parent) || ast.IsNewExpression(parent) {
		for _, argument := range tsx.Arguments(parent) {
			if tsx.Unreparse(argument) == reference {
				return !isDeclaredOnly(parent.Expression(), trace)
			}
		}
	}
	if ast.IsVariableDeclaration(parent) {
		return tsx.Unreparse(parent.Initializer()) == reference
	}
	if ast.IsPropertyAssignment(parent) {
		return tsx.Unreparse(parent.Initializer()) == reference && !ast.IsReturnStatement(tsx.Parent(tsx.Parent(parent)))
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return tsx.Unreparse(binary.Right) == reference && binary.OperatorToken.Kind == ast.KindEqualsToken
	}
	// `return { ids }` only hands the finished value back; an object kept or passed on is an alias.
	return ast.IsShorthandPropertyAssignment(parent) && !ast.IsReturnStatement(tsx.Parent(tsx.Parent(parent)))
}

func IsAmbient(declaration *ast.Node) bool {
	return ast.GetSourceFileOfNode(declaration).IsDeclarationFile ||
		ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsAmbient != 0
}
