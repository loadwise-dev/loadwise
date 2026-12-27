package coreautofocus

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Whether an effect that fills a node runs each time that node is shown.

// conditionsOf are the expressions that decide whether the component shows the node: conditions around it, the lists it
// is repeated for, and what makes the component return something else first.
func (fills *refFills) conditionsOf(shown *ast.Node) []*ast.Node {
	var conditions []*ast.Node
	for node := shown; node.Parent != nil && node != fills.component; node = node.Parent {
		switch parent := node.Parent; {
		case ast.IsConditionalExpression(parent):
			conditions = append(conditions, conjuncts(parent.AsConditionalExpression().Condition)...)
		case isConjunction(parent) && parent.AsBinaryExpression().Right == node:
			conditions = append(conditions, conjuncts(parent.AsBinaryExpression().Left)...)
		case ast.IsIfStatement(parent):
			conditions = append(conditions, conjuncts(parent.Expression())...)
		case ast.IsFunctionLike(node) && ast.IsCallExpression(parent):
			conditions = append(conditions, parent.Expression())
		case ast.IsBlock(parent):
			conditions = append(conditions, returningStatements(parent, node)...)
		}
	}
	return conditions
}

// runsWhenShown is true for a write that an effect of the component reaches each time the node is there.
func (fills *refFills) runsWhenShown(write *ast.Node, holder string, conditions []*ast.Node) bool {
	for node := write; node.Parent != nil && node != fills.component; node = node.Parent {
		parent := node.Parent
		if ast.IsCallExpression(parent) && ast.IsFunctionLike(node) {
			if slices.Contains(fillingEffects, calledName(parent)) {
				return fills.isEffectFor(parent, node, conditions)
			}
			if !fills.visitsKeptNodes(node) {
				return false
			}
		} else if !fills.alwaysReaches(parent, node, holder, conditions) {
			return false
		}
	}
	return false
}

// alwaysReaches is true when running the parent runs the node in it, as long as the button is shown.
func (fills *refFills) alwaysReaches(parent, node *ast.Node, holder string, conditions []*ast.Node) bool {
	switch parent.Kind {
	case ast.KindExpressionStatement, ast.KindParenthesizedExpression, ast.KindAwaitExpression, ast.KindVoidExpression,
		ast.KindArrowFunction, ast.KindFunctionExpression:
		return true
	case ast.KindBlock:
		return !slices.ContainsFunc(returningStatements(parent, node), func(statement *ast.Node) bool { return !fills.returnsWithoutNode(statement, holder) })
	case ast.KindIfStatement:
		return node == parent.AsIfStatement().ThenStatement && fills.allHold(parent.Expression(), holder, conditions)
	case ast.KindBinaryExpression:
		binary := parent.AsBinaryExpression()
		return isConjunction(parent) && node == binary.Right && fills.allHold(binary.Left, holder, conditions)
	}
	return false
}

// isEffectFor is true for an effect in the body of the component that runs again when a condition of the node changes.
func (fills *refFills) isEffectFor(call, callback *ast.Node, conditions []*ast.Node) bool {
	arguments := tsx.Arguments(call)
	if arguments[0] != callback || !ast.IsExpressionStatement(call.Parent) || call.Parent.Parent != fills.component.Body() {
		return false
	}
	if len(arguments) == 1 {
		return true
	}
	if !ast.IsArrayLiteralExpression(arguments[1]) {
		return false
	}
	inputs := identifiersIn(arguments[1])
	return !slices.ContainsFunc(conditions, func(condition *ast.Node) bool {
		return !slices.ContainsFunc(identifiersIn(condition), func(name string) bool { return slices.Contains(inputs, name) })
	})
}

// allHold is true when each part of the condition asks for the node, or is a condition under which it is shown.
func (fills *refFills) allHold(condition *ast.Node, holder string, conditions []*ast.Node) bool {
	return !slices.ContainsFunc(conjuncts(condition), func(part *ast.Node) bool {
		return !fills.isNode(part, holder) && !slices.ContainsFunc(conditions, func(shown *ast.Node) bool {
			return isWhenTrue(shown) && tsx.Text(fills.file, shown) == tsx.Text(fills.file, part)
		})
	})
}

// isWhenTrue is false for the condition of a branch that shows the node when it does not hold.
func isWhenTrue(condition *ast.Node) bool {
	for node := condition; node.Parent != nil; node = node.Parent {
		switch parent := node.Parent; {
		case ast.IsParenthesizedExpression(parent):
		case isConjunction(parent):
			if parent.AsBinaryExpression().Left == node {
				return true
			}
		default:
			return false
		}
	}
	return false
}

func (fills *refFills) isNode(expression *ast.Node, holder string) bool {
	return fills.isCurrent(expression) || isNamed(expression, holder)
}

// returnsWithoutNode reads `if (!ref.current) return`.
func (fills *refFills) returnsWithoutNode(statement *ast.Node, holder string) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	condition := bareExpression(statement.Expression())
	return ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		fills.isNode(condition.AsPrefixUnaryExpression().Operand, holder)
}

// returningStatements are the statements of the block before one of them that may leave the function.
func returningStatements(block, before *ast.Node) []*ast.Node {
	var returning []*ast.Node
	for _, statement := range block.Statements() {
		if statement == before {
			break
		}
		if leavesFunction(statement) {
			returning = append(returning, statement)
		}
	}
	return returning
}

func leavesFunction(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	return node.Kind == ast.KindReturnStatement || node.Kind == ast.KindThrowStatement || node.ForEachChild(leavesFunction)
}

func isConjunction(node *ast.Node) bool {
	return ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken
}

func conjuncts(condition *ast.Node) []*ast.Node {
	condition = bareExpression(condition)
	if isConjunction(condition) {
		return append(conjuncts(condition.AsBinaryExpression().Left), conjuncts(condition.AsBinaryExpression().Right)...)
	}
	return []*ast.Node{condition}
}

func identifiersIn(expression *ast.Node) []string {
	var names []string
	tsx.ForEachDescendant(expression, func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			names = append(names, node.Text())
		}
	})
	return names
}

// Renderers that turn markup or a formula into text in the node they are given, by their package.
var textRenderers = map[importedComponent]map[string]rendererArguments{
	{"obsidian", "MarkdownRenderer"}: {"render": {text: 1, node: 2}, "renderMarkdown": {text: 0, node: 1}},
	{"katex", defaultExport}:         {"render": {text: 0, node: 1}},
}

type rendererArguments struct{ text, node int }

// nameWriteOf reads an assignment, a setAttribute call or a renderer call that gives an element text or a label.
func (code *componentCode) nameWriteOf(node *ast.Node) (refWrite, bool) {
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		target := bareExpression(node.AsBinaryExpression().Left)
		if ast.IsPropertyAccessExpression(target) && slices.Contains(namingProperties, target.Name().Text()) {
			return refWrite{node, target.Expression(), node.AsBinaryExpression().Right}, true
		}
		return refWrite{}, false
	}
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
		return refWrite{}, false
	}
	receiver, arguments := node.Expression().Expression(), tsx.Arguments(node)
	if calledName(node) == "setAttribute" && len(arguments) == 2 && ast.IsStringLiteralLike(arguments[0]) &&
		slices.Contains([]string{"aria-label", "title"}, arguments[0].Text()) {
		return refWrite{node, receiver, arguments[1]}, true
	}
	// A variable of the renderer's name would stand for something else.
	if !ast.IsIdentifier(receiver) || len(code.variables[receiver.Text()]) > 0 {
		return refWrite{}, false
	}
	places, known := textRenderers[code.imports[receiver.Text()]][calledName(node)]
	if !known || len(arguments) <= max(places.text, places.node) {
		return refWrite{}, false
	}
	return refWrite{node, arguments[places.node], arguments[places.text]}, true
}

// mayBeBlank is true for a text that is written empty, or falls back to empty.
func mayBeBlank(text *ast.Node) bool {
	text = bareExpression(text)
	switch {
	case ast.IsStringLiteralLike(text):
		return strings.TrimSpace(text.Text()) == ""
	case text.Kind == ast.KindNullKeyword || isNamed(text, "undefined"):
		return true
	case ast.IsConditionalExpression(text):
		branches := text.AsConditionalExpression()
		return mayBeBlank(branches.WhenTrue) || mayBeBlank(branches.WhenFalse)
	case ast.IsBinaryExpression(text):
		operator := text.AsBinaryExpression().OperatorToken.Kind
		return (operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken || operator == ast.KindAmpersandAmpersandToken) &&
			mayBeBlank(text.AsBinaryExpression().Right)
	}
	return false
}
