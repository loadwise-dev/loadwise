package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A row or a padded box around a checkbox often repeats what the checkbox does, to give the mouse a larger target. It
// leaves out the clicks on the checkbox, which make the change themselves.

const widenedChoiceReason = "The click only widens the mouse area of the labelled checkbox inside, which makes the same change from the keyboard."

// eventText stands for the event, or for the new state that a checkbox component reports.
const eventText = "$event"

// stateCall is the one call a handler makes past its early returns, with the names of its parameters filled in.
type stateCall struct {
	function  string
	arguments []string
	// guards are the terms that hold past the early returns.
	guards []string
}

var plainState = regexp.MustCompile(`^[\w$.]+(?:\([\w$.,'"]*\)|\[[\w$.]+\])?$`)

// Without the spaces of a type assertion the word runs on, `event.targetasHTMLElement`.
var readsClicked = regexp.MustCompile(`\$event\.target`)

// The names a selector or a tag test gives the checkbox. A component draws its checkbox as a button.
var nativeChoiceName = regexp.MustCompile(`(?i)input|checkbox|label`)
var drawnChoiceName = regexp.MustCompile(`(?i)input|checkbox|label|button|switch`)
var ownAreaOnly = regexp.MustCompile(`^\$event\.target==\$event\.currentTarget$`)

// A test that is left to a function, which is handed what was clicked: `mayToggle({ locked, target: event.target })`.
var askedFunction = regexp.MustCompile(`^!?[\w$]+\(.*\)$`)
var reportsState = regexp.MustCompile(`^(?:!!\$event|Boolean\(\$event\)|\$event(?:===true|==true|\.target\.checked|\.currentTarget\.checked)?)$`)

func widensInnerChoice(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if !slices.ContainsFunc(template.WalkElements(element.Children), isStateChoice) {
		return false
	}
	click := template.AttributeNamed(element, "onclick")
	if !answersEveryClick(click, document) {
		return false
	}
	calls := stateCallsOf(element, wholeHandler(document, click), context)
	return len(calls) > 0 && rendersInside(element, context.Ancestors, document, func(choice *template.MarkupElement, path []*template.MarkupElement) bool {
		return isStateChoice(choice) && !choice.HasSpreadAttributes && !outOfKeyboardReach(choice, document) && !onlyDrawsChoice(choice, document) &&
			isOperable(choice, path, context) && namingOf(choice, path, context) == hasName && slices.ContainsFunc(calls, func(call stateCall) bool { return choiceMakesCall(choice, call, context) })
	})
}

func isStateChoice(part *template.MarkupElement) bool {
	return isChoiceComponent(part) || part.TagName == "input" && template.IsStaticValue(part, "type", "checkbox")
}

// choiceMakesCall: the checkbox shows the state that the click turns around, and hands its new state to the same
// function.
func choiceMakesCall(choice *template.MarkupElement, click stateCall, context *RuleContext) bool {
	document := context.Document
	if !click.leavesOut(choice) && !keepsClick(choice, document) || !enabledWhileClickActs(choice, click, document) {
		return false
	}
	last := len(click.arguments) - 1
	return slices.ContainsFunc(choiceStates, func(name string) bool {
		shown := template.AttributeNamed(choice, name)
		return shown != nil && shown.Value.Kind == template.MarkupValueDynamic &&
			turnsAround(click.arguments[last], compactCode(strings.Trim(template.WrittenValue(document, shown), "{}")))
	}) && slices.ContainsFunc(choiceEvents, func(name string) bool {
		change := template.AttributeNamed(choice, name)
		return change != nil && slices.ContainsFunc(stateCallsOf(choice, wholeHandler(document, change), context), func(made stateCall) bool {
			return made.function == click.function && len(made.arguments) == last+1 && len(made.guards) == 0 &&
				slices.Equal(made.arguments[:last], click.arguments[:last]) && reportsNewState(choice, made.arguments[last])
		})
	})
}

// leavesOut: the click does nothing when it landed on the checkbox.
func (click stateCall) leavesOut(choice *template.MarkupElement) bool {
	name := drawnChoiceName
	if choice.IsIntrinsic {
		name = nativeChoiceName
	}
	return slices.ContainsFunc(click.guards, func(term string) bool {
		if !readsClicked.MatchString(term) {
			return false
		}
		return ownAreaOnly.MatchString(term) || askedFunction.MatchString(term) ||
			(strings.HasPrefix(term, "!") || strings.Contains(term, "!=")) && name.MatchString(term)
	})
}

// reportsNewState: a native checkbox hands over the event, whose field holds the new state.
func reportsNewState(choice *template.MarkupElement, value string) bool {
	return reportsState.MatchString(value) && (!choice.IsIntrinsic || strings.HasSuffix(value, ".checked"))
}

func turnsAround(value, state string) bool {
	return plainState.MatchString(state) && (value == "!"+state || value == state+"!==true" || value == state+"!=true")
}

// enabledWhileClickActs: whatever disables the checkbox also keeps the click from acting.
func enabledWhileClickActs(choice *template.MarkupElement, click stateCall, document *template.MarkupDocument) bool {
	terms, readable := enabledTerms(choice, document)
	return readable && !slices.ContainsFunc(terms, func(term string) bool {
		return !slices.ContainsFunc(click.guards, func(guard string) bool {
			// A function that is handed both the state and what was clicked weighs the two.
			weighed := askedFunction.MatchString(guard) && readsClicked.MatchString(guard) && usesName(guard, strings.TrimPrefix(term, "!"))
			return guard == term || weighed
		})
	})
}

// stateCallsOf reads the handler as written and, when it runs a function of the file, as what that function does.
func stateCallsOf(element *template.MarkupElement, handler string, context *RuleContext) []stateCall {
	file := parseCode("("+handler+")", core.ScriptKindTSX)
	if file == nil || len(tsx.Statements(file.AsNode())) != 1 || !ast.IsExpressionStatement(tsx.Statements(file.AsNode())[0]) {
		return nil
	}
	reader := &stateCallReader{element: element, context: context}
	expression := bareExpression(tsx.Statements(file.AsNode())[0].Expression())
	switch {
	case ast.IsFunctionExpressionOrArrowFunction(expression):
		return reader.function(expression, []string{eventText}, nil, 0)
	case ast.IsIdentifier(expression) || ast.IsPropertyAccessExpression(expression):
		return reader.call(expression, []string{eventText}, nil, 0)
	case ast.IsCallExpression(expression):
		return reader.call(expression.Expression(), reader.arguments(expression, nil), nil, 0)
	}
	return nil
}

type stateCallReader struct {
	element *template.MarkupElement
	context *RuleContext
}

// How many functions are followed from the handler.
const stateCallDepth = 2

func (reader *stateCallReader) call(callee *ast.Node, arguments, guards []string, depth int) []stateCall {
	name := strings.TrimPrefix(compactCode(sourceOf(callee)), "this.")
	if len(arguments) == 0 || !reference.MatchString(name) {
		return nil
	}
	calls := []stateCall{{name, arguments, guards}}
	if depth >= stateCallDepth || !identifier.MatchString(name) {
		return calls
	}
	function := functionNear(reader.element, name, reader.context)
	if function == nil || reader.usesHiddenName(function) {
		return calls
	}
	return append(calls, reader.function(function, arguments, guards, depth+1)...)
}

// usesHiddenName: a name that a loop around the element hands out means something else in a function outside it.
func (reader *stateCallReader) usesHiddenName(function *ast.Node) bool {
	own := boundNames(function)
	return slices.ContainsFunc(namesHidingFrom(reader.element, function, reader.context), func(name string) bool {
		return !slices.Contains(own, name) && usesName(sourceOf(function.Body()), name)
	})
}

// function reads early returns, then one call.
func (reader *stateCallReader) function(function *ast.Node, arguments, guards []string, depth int) []stateCall {
	values := map[string]string{}
	for index, parameter := range function.Parameters() {
		name := declaredIdentifier(parameter)
		if name == "" || index >= len(arguments) || parameter.Initializer() != nil {
			return nil
		}
		values[name] = arguments[index]
	}
	body := function.Body()
	if body == nil {
		return nil
	}
	if !ast.IsBlock(body) {
		return reader.lastCall(body, values, guards, depth)
	}
	statements := tsx.Statements(body)
	for index, statement := range statements {
		switch {
		case index == len(statements)-1:
			if ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement) {
				return reader.lastCall(statement.Expression(), values, guards, depth)
			}
		case ast.IsIfStatement(statement) && onlyLeaves(statement.AsIfStatement()):
			terms, parsed := conditionTerms(replaceNames(sourceOf(statement.AsIfStatement().Expression), values), false)
			if !parsed {
				return nil
			}
			guards = append(slices.Clone(guards), terms...)
		case !ast.IsExpressionStatement(statement) || !eventOnlyCall.MatchString(strings.TrimSpace(sourceOf(statement))):
			return nil
		}
	}
	return nil
}

func (reader *stateCallReader) lastCall(expression *ast.Node, values map[string]string, guards []string, depth int) []stateCall {
	expression = bareExpression(expression)
	if expression == nil || !ast.IsCallExpression(expression) {
		return nil
	}
	return reader.call(expression.Expression(), reader.arguments(expression, values), guards, depth)
}

func (reader *stateCallReader) arguments(call *ast.Node, values map[string]string) []string {
	var arguments []string
	for _, argument := range tsx.Arguments(call) {
		arguments = append(arguments, compactCode(replaceNames(sourceOf(argument), values)))
	}
	return arguments
}

func sourceOf(node *ast.Node) string {
	return ast.GetSourceFileOfNode(node).Text()[node.Pos():node.End()]
}
