package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// What a condition of a delegating handler says about the click: given means it holds only when a native button or link
// was clicked, missing means it holds whenever none was.

func (reader *clickReader) given(condition *ast.Node) bool {
	condition = bareExpression(condition)
	switch {
	case condition == nil:
		return false
	case ast.IsBinaryExpression(condition):
		return reader.givenByOperation(condition.AsBinaryExpression())
	case ast.IsPrefixUnaryExpression(condition):
		return condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken && reader.missing(condition.AsPrefixUnaryExpression().Operand)
	case ast.IsConditionalExpression(condition):
		choice := condition.AsConditionalExpression()
		return isNothing(choice.WhenFalse) && (reader.given(choice.Condition) || reader.given(choice.WhenTrue))
	}
	return reader.readsControl(condition) || reader.helper(condition).tells
}

func (reader *clickReader) givenByOperation(operation *ast.BinaryExpression) bool {
	left, right := operation.Left, bareExpression(operation.Right)
	switch operation.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return reader.given(left) || reader.given(right)
	case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
		return reader.given(left) && (reader.given(right) || isNothing(right) || isEmptyText(right))
	case ast.KindInstanceOfKeyword:
		return reader.readsControl(left) || reader.isClicked(left) && ast.IsIdentifier(right) && nativeControlClass[right.Text()]
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
		return reader.controls.isControlTag(right) && reader.readsTagName(left) || isWrittenValue(right) && reader.readsControl(left)
	case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		return reader.comparesToAbsent(left, right, operation.OperatorToken.Kind == ast.KindExclamationEqualsEqualsToken)
	}
	return false
}

func (reader *clickReader) missing(condition *ast.Node) bool {
	condition = bareExpression(condition)
	switch {
	case condition == nil:
		return false
	case ast.IsPrefixUnaryExpression(condition):
		return condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken && reader.given(condition.AsPrefixUnaryExpression().Operand)
	case !ast.IsBinaryExpression(condition):
		return false
	}
	operation := condition.AsBinaryExpression()
	left, right := operation.Left, bareExpression(operation.Right)
	switch operation.OperatorToken.Kind {
	case ast.KindBarBarToken:
		return reader.missing(left) || reader.missing(right)
	case ast.KindAmpersandAmpersandToken:
		return reader.missing(left) && reader.missing(right)
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
		return reader.comparesToAbsent(left, right, operation.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken)
	case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		return reader.controls.isControlTag(right) && reader.readsTagName(left) || isWrittenValue(right) && reader.readsControl(left)
	}
	return false
}

var nativeControlClass = map[string]bool{"HTMLAnchorElement": true, "HTMLButtonElement": true}

func isEmptyText(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) && value.Text() == ""
}

// isWrittenValue: with `?.` a comparison to a variable also holds when both sides are undefined.
func isWrittenValue(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) && !isEmptyText(value) || value.Kind == ast.KindNumericLiteral || value.Kind == ast.KindTrueKeyword
}

// readsControl accepts a value that is there only when a control was clicked: the control that was looked up, or a
// property or attribute that nothing but a control has. `link?.href.startsWith("/")` is read from the inside out.
func (reader *clickReader) readsControl(value *ast.Node) bool {
	whole := bareExpression(value)
	for value = whole; value != nil; value = innerValue(value) {
		// What is read from an empty text, such as its length, is there for every click.
		isFound := ast.IsIdentifier(value) && reader.found[value.Text()] && (value == whole || reader.absent[value.Text()] != emptyText)
		if isFound || reader.readsControlMark(value) {
			return true
		}
	}
	return false
}

func innerValue(value *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(value) || ast.IsCallExpression(value) || ast.IsElementAccessExpression(value) {
		return bareExpression(value.Expression())
	}
	return nil
}

// readsControlMark: what was clicked matches a selector for controls, has an address or carries the data attribute of a
// button.
func (reader *clickReader) readsControlMark(value *ast.Node) bool {
	if ast.IsPropertyAccessExpression(value) {
		owner, name := bareExpression(value.Expression()), value.Name().Text()
		if ast.IsPropertyAccessExpression(owner) && owner.Name().Text() == "dataset" {
			return reader.isClicked(owner.Expression()) && reader.controls.marksControls("[data-"+dashed(name)+"]")
		}
		return name == "href" && reader.isClicked(owner)
	}
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) != 1 || !reader.isClicked(calledOn(value)) {
		return false
	}
	argument := reader.writtenText(tsx.Arguments(value)[0])
	switch calledName(value) {
	case "closest", "matches":
		return reader.controls.selectsControls(argument)
	case "getAttribute", "hasAttribute":
		return argument == "href" || strings.HasPrefix(argument, "data-") && reader.controls.marksControls("["+argument+"]")
	}
	return false
}

var upperLetter = regexp.MustCompile(`[A-Z]`)

func dashed(name string) string {
	return upperLetter.ReplaceAllStringFunc(name, func(letter string) string { return "-" + strings.ToLower(letter) })
}

// writtenText is a text written in place or in a constant of the script, "" for any other value.
func (reader *clickReader) writtenText(value *ast.Node) string {
	value = bareExpression(value)
	if ast.IsIdentifier(value) {
		declarations := reader.code.variables[value.Text()]
		if len(declarations) != 1 || !ast.IsVariableDeclaration(declarations[0]) || !ast.IsVarConst(declarations[0]) {
			return ""
		}
		value = valueOf(declarations)
	}
	if value == nil || !ast.IsStringLiteralLike(value) {
		return ""
	}
	return value.Text()
}

// isClicked: the event's target, a name that holds it, or an element around it.
func (reader *clickReader) isClicked(value *ast.Node) bool {
	value = bareExpression(value)
	switch {
	case value == nil:
		return false
	case ast.IsIdentifier(value):
		return reader.clicked[value.Text()]
	case ast.IsConditionalExpression(value):
		return isNothing(value.AsConditionalExpression().WhenFalse) && reader.isClicked(value.AsConditionalExpression().WhenTrue)
	case !ast.IsPropertyAccessExpression(value):
		return false
	}
	switch value.Name().Text() {
	case "target", "srcElement":
		return reader.event != "" && referencePath(value.Expression()) == reader.event
	case "parentElement", "parentNode":
		return reader.isClicked(value.Expression())
	}
	return false
}

func (reader *clickReader) readsTagName(value *ast.Node) bool {
	value = bareExpression(value)
	if ast.IsCallExpression(value) && (calledName(value) == "toLowerCase" || calledName(value) == "toUpperCase") {
		value = calledOn(value)
	}
	return value != nil && ast.IsPropertyAccessExpression(value) && (value.Name().Text() == "tagName" || value.Name().Text() == "nodeName") &&
		reader.isClicked(value.Expression())
}

// Functions that only answer a question about a value, beside those a handler that moves focus calls.
var answeringCalls = map[string]bool{}

func init() {
	for _, name := range strings.Fields("test match querySelectorAll matchMedia trim slice split indexOf find some filter every map at has String Number getBoundingClientRect") {
		answeringCalls[name] = true
	}
}

// onlyAnswers: evaluating the expression changes nothing.
func onlyAnswers(expression *ast.Node) bool {
	answers := true
	check := func(node *ast.Node) {
		if changesSomething(node) && !(ast.IsCallExpression(node) && (answeringCalls[calledName(node)] || replacesText(node))) {
			answers = false
		}
	}
	check(expression)
	tsx.ForEachDescendant(expression, check)
	return answers
}

// replacesText tells `text.replace("a", "b")` from `router.replace("/list")`, which goes to another page.
func replacesText(call *ast.Node) bool {
	return calledName(call) == "replace" && len(tsx.Arguments(call)) == 2 && !navigator.MatchString(referencePath(calledOn(call)))
}

var navigator = regexp.MustCompile(`(?i)(?:router|history|location|navigation)$`)

// missesContent: the condition holds only when the click landed beside something, `!target.closest(".card")`, or on the
// element itself.
func (reader *clickReader) missesContent(condition *ast.Node) bool {
	condition = bareExpression(condition)
	if ast.IsPrefixUnaryExpression(condition) {
		return condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken && reader.hitsContent(condition.AsPrefixUnaryExpression().Operand)
	}
	if ast.IsCallExpression(condition) && calledName(condition) == "contains" && len(tsx.Arguments(condition)) == 1 {
		return reader.isOwnClass(calledOn(condition), "classList", tsx.Arguments(condition)[0])
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	operation := condition.AsBinaryExpression()
	switch operation.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return reader.missesContent(operation.Left) || reader.missesContent(operation.Right)
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
		right := bareExpression(operation.Right)
		return reader.isClicked(operation.Left) && ast.IsPropertyAccessExpression(right) && right.Name().Text() == "currentTarget" ||
			reader.isOwnClass(operation.Left, "className", right)
	}
	return false
}

// hitsContent: the condition asks for something in the element that was clicked.
func (reader *clickReader) hitsContent(condition *ast.Node) bool {
	condition = bareExpression(condition)
	if ast.IsBinaryExpression(condition) && condition.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
		return reader.hitsContent(condition.AsBinaryExpression().Left) || reader.hitsContent(condition.AsBinaryExpression().Right)
	}
	return ast.IsCallExpression(condition) && slices.Contains([]string{"closest", "matches", "hasAttribute"}, calledName(condition)) &&
		reader.isClicked(calledOn(condition))
}

// isOwnClass: what was clicked is asked for a class that the element itself is written with.
func (reader *clickReader) isOwnClass(read *ast.Node, property string, class *ast.Node) bool {
	read, class = bareExpression(read), bareExpression(class)
	return read != nil && ast.IsPropertyAccessExpression(read) && read.Name().Text() == property && reader.isClicked(read.Expression()) &&
		ast.IsStringLiteralLike(class) && slices.Contains(classWord.FindAllString(ownNames(reader.controls.element, reader.controls.context.Document), -1), class.Text())
}

var selectionWord = regexp.MustCompile(`(?i)select|highlight|active`)
var droppingCall = regexp.MustCompile(`^(?i:clear|deselect|unselect|reset)\w*$`)

// emptiesSelection: the call empties the selection, `setSelected(null)`, `clearSelection()` or an update that only writes
// null to the selected item.
func emptiesSelection(action *ast.Node) bool {
	if !ast.IsCallExpression(action) {
		return false
	}
	name, arguments := calledName(action), tsx.Arguments(action)
	if droppingCall.MatchString(name) || name == "deselect" {
		return len(arguments) == 0 && selectionWord.MatchString(name)
	}
	if len(arguments) != 1 {
		return false
	}
	if selectionWord.MatchString(name) {
		return isEmptyValue(arguments[0])
	}
	return ast.IsObjectLiteralExpression(bareExpression(arguments[0])) && emptiesSelectedItem(bareExpression(arguments[0]))
}

func isEmptyValue(value *ast.Node) bool {
	value = bareExpression(value)
	return isNothing(value) || ast.IsStringLiteralLike(value) && value.Text() == "" ||
		ast.IsArrayLiteralExpression(value) && len(value.Elements()) == 0
}

// The name of an update that does more than write the state beside it, `{ type: "deleteAll", selected: null }`.
var changesMore = regexp.MustCompile(`(?i)delete|remove|create|add|save|submit|send|reset|duplicate|move|close`)

// emptiesSelectedItem reads `{ type: "setUi", ui: { itemSelector: null } }`: every state it writes is the selected item.
func emptiesSelectedItem(update *ast.Node) bool {
	empties := false
	for _, property := range update.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		value := bareExpression(property.Initializer())
		switch {
		case ast.IsObjectLiteralExpression(value):
			if !emptiesSelectedItem(value) {
				return false
			}
			empties = true
		case isEmptyValue(value) && value.Kind != ast.KindFalseKeyword:
			if !selectionWord.MatchString(declaredIdentifier(property)) {
				return false
			}
			empties = true
		case ast.IsStringLiteralLike(value) && changesMore.MatchString(value.Text()):
			return false
		case !ast.IsStringLiteralLike(value) && value.Kind != ast.KindFalseKeyword && value.Kind != ast.KindTrueKeyword:
			return false
		}
	}
	return empties
}
