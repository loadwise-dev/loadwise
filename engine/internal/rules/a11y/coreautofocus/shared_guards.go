package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// calleeAsks are the terms without which the only function of the click returns before it does anything. A control that
// is disabled for one of them is missing only while the click does nothing either.
func calleeAsks(element *template.MarkupElement, click *clickAction, context *RuleContext) []string {
	called := calledFunction.FindStringSubmatch(click.calls)
	if called == nil || strings.Contains(click.calls, ";") {
		return nil
	}
	function := functionNear(element, called[1], context)
	if function == nil || function.Body() == nil || !ast.IsBlock(function.Body()) {
		return nil
	}
	hidden := namesHidingFrom(element, function, context)
	inner := slices.Clone(hidden)
	passed := strings.Split(strings.TrimSuffix(click.calls[len(called[0]):], ")"), ",")
	for index, parameter := range tsx.Parameters(function) {
		name := declaredIdentifier(parameter)
		inner = append(append(inner, boundNames(parameter)...), name)
		// In `toggle(group)` the parameter `group` is what the page calls `group` too.
		if index < len(passed) && name != "" && strings.TrimSpace(passed[index]) == name {
			hidden = slices.DeleteFunc(hidden, func(hiding string) bool { return hiding == name })
			continue
		}
		hidden = append(append(hidden, boundNames(parameter)...), name)
	}
	source := ast.GetSourceFileOfNode(function).Text()
	var asks []string
	statements := tsx.Statements(function.Body())
	for index, statement := range statements {
		if index == len(statements)-1 && ast.IsIfStatement(statement) && statement.AsIfStatement().ElseStatement == nil {
			asks = append(asks, termsOf(source, statement.AsIfStatement().Expression)...)
		}
		if !ast.IsIfStatement(statement) || !onlyLeaves(statement.AsIfStatement()) {
			break
		}
		asks = append(asks, oppositeTerms(source, statement.AsIfStatement().Expression)...)
	}
	var shared []string
	for _, term := range asks {
		names := hidden
		if member := asInTemplate(term, context); member != term {
			// `this.group` is not the `group` of a loop or parameter.
			term, names = member, inner
		}
		if !slices.ContainsFunc(names, func(name string) bool { return name != "" && usesName(term, name) }) {
			shared = append(shared, term)
		}
	}
	return shared
}

// A member of the component: `this.busy`, the prop `props.busy` or the ref `busy.value`.
var memberOwner = regexp.MustCompile(`(^|[^\w$.])(?:this|props)\.([A-Za-z_$])`)
var valueOfRef = regexp.MustCompile(`(^|[^\w$.])([\w$]+)\.value\b`)

// asInTemplate writes a term of the script the way the component's template does, where members and refs stand by name.
func asInTemplate(term string, context *RuleContext) string {
	if isScriptFile(context.Document.File) {
		return term
	}
	term = memberOwner.ReplaceAllString(term, "$1$2")
	if strings.HasSuffix(context.Document.File, ".vue") {
		term = valueOfRef.ReplaceAllString(term, "$1$2")
	}
	return term
}

// onlyLeaves accepts `if (busy) return` without an else.
func onlyLeaves(question *ast.IfStatement) bool {
	then := branchStatements(question)
	return question.ElseStatement == nil && len(then) == 1 && ast.IsReturnStatement(then[0]) && then[0].Expression() == nil
}

func branchStatements(question *ast.IfStatement) []*ast.Node {
	if ast.IsBlock(question.ThenStatement) {
		return tsx.Statements(question.ThenStatement)
	}
	return []*ast.Node{question.ThenStatement}
}
