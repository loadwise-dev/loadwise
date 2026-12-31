package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A Vue row often lets a click anywhere on it run what one of its buttons runs: add the layer when a checkbox button
// is shown, else expand it when the caret button is. When every branch of the row's handler is exactly the handler of
// a native button inside the row, rendered under the same condition, and each button stops its own click, the row is
// only a larger mouse target and keyboard users lose nothing.

// Only a handler without parameters: one that reads its event can act on whatever was clicked.
var parameterlessOpening = regexp.MustCompile(`^[^{}()]*\(\s*\)[^{}()]*?\{`)
var ifOpening = regexp.MustCompile(`^if\s*\(`)
var elseOpening = regexp.MustCompile(`^else\b\s*`)
var renderDirective = regexp.MustCompile(`\sv-(?:if|show)\s*=\s*"([^"]*)"`)

// A sibling branch renders only when other conditions fail, and a loop may render nothing at all.
var unprovenRender = regexp.MustCompile(`\sv-(?:else(?:-if)?|for)\b`)

// A template reads a script ref without the `.value` the script writes.
var refValue = regexp.MustCompile(`\.value\b`)

// branchAction is what a handler runs, as handlerCalls writes it, under the render condition it asks for first ("" when
// it always runs).
type branchAction struct{ guard, calls string }

func repeatsInnerButtonBranches(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if !strings.HasSuffix(document.File, ".vue") || len(element.Children) == 0 {
		return false
	}
	click := template.AttributeNamed(element, "onclick")
	if click == nil || !vueClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return false
	}
	actions, parsed := rowActions(handlerStatements(context, clickHandlerName(element, document)))
	if !parsed {
		return false
	}
	offered := innerButtonActions(element, context)
	for _, action := range actions {
		if !slices.ContainsFunc(offered, func(button branchAction) bool {
			return button.calls == action.calls && (button.guard == "" || button.guard == action.guard)
		}) {
			return false
		}
	}
	return true
}

// handlerStatements is the body of the named parameterless function, "" when there is none.
func handlerStatements(context *RuleContext, name string) string {
	declared := handlerBody(context, name)
	opening := parameterlessOpening.FindStringIndex(declared)
	if opening == nil {
		return ""
	}
	body := strings.TrimSpace(declared[opening[1]:])
	// A declaration written on one line keeps its closing brace.
	if strings.Count(body, "}") > strings.Count(body, "{") {
		body = strings.TrimSuffix(body, "}")
	}
	return body
}

// rowActions reads a body that is either plain calls and assignments or a single if/else-if chain of them.
func rowActions(body string) ([]branchAction, bool) {
	var statements []string
	for _, statement := range topLevelStatements(body) {
		if !eventOnlyStatement.MatchString(statement) {
			statements = append(statements, statement)
		}
	}
	if len(statements) == 1 && ifOpening.MatchString(statements[0]) {
		return ifChainActions(statements[0])
	}
	calls := handlerCalls(body)
	return []branchAction{{calls: calls}}, calls != ""
}

func ifChainActions(chain string) ([]branchAction, bool) {
	var actions []branchAction
	for rest := chain; ; {
		guard := ""
		if opening := ifOpening.FindString(rest); opening != "" {
			condition, after, found := bracketed(rest[len(opening)-1:], '(', ')')
			if !found {
				return nil, false
			}
			guard, rest = renderGuard(condition), strings.TrimSpace(after)
		}
		block, after, found := bracketed(rest, '{', '}')
		calls := handlerCalls(block)
		if !found || calls == "" {
			return nil, false
		}
		actions = append(actions, branchAction{guard, calls})
		after = strings.TrimSpace(after)
		if after == "" {
			return actions, true
		}
		// An else branch without its own condition runs whenever the others do not, so only an always-shown
		// button covers it.
		elsePart := elseOpening.FindString(after)
		if elsePart == "" || guard == "" {
			return nil, false
		}
		rest = after[len(elsePart):]
	}
}

// bracketed cuts the text inside the bracket that opens the text from what follows its matching close.
func bracketed(text string, open, close byte) (inside, after string, found bool) {
	if text == "" || text[0] != open {
		return "", "", false
	}
	depth, quote := 0, byte(0)
	for index := 0; index < len(text); index++ {
		character := text[index]
		switch {
		case quote != 0:
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
		case strings.IndexByte("'\"`", character) >= 0:
			quote = character
		case character == open:
			depth++
		case character == close:
			depth--
			if depth == 0 {
				return text[1:index], text[index+1:], true
			}
		}
	}
	return "", "", false
}

func renderGuard(condition string) string {
	return strings.Join(strings.Fields(refValue.ReplaceAllString(condition, "")), "")
}

// innerButtonActions lists what each keyboard-usable native button inside the element runs on its own stopped click,
// with the one render condition on the way to it. A component in between may render anything, and an element with a
// click handler may stop the click, so neither is looked through.
func innerButtonActions(element *template.MarkupElement, context *RuleContext) []branchAction {
	document := context.Document
	var actions []branchAction
	var collect func(children, ancestors []*template.MarkupElement, guard string)
	collect = func(children, ancestors []*template.MarkupElement, guard string) {
		for _, child := range children {
			childGuard, shown := childRenderGuard(child, document, guard)
			if !shown {
				continue
			}
			if child.TagName == "button" {
				actions = append(actions, buttonActions(child, ancestors, childGuard, context)...)
				continue
			}
			if !template.HasAttribute(child, "onclick") {
				collect(child.Children, append(ancestors[:len(ancestors):len(ancestors)], child), childGuard)
			}
		}
	}
	collect(element.Children, append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element), "")
	return actions
}

// childRenderGuard is the render condition that holds for the child, false when the child may be left out or hidden
// for a reason the source does not spell out as one condition.
func childRenderGuard(child *template.MarkupElement, document *template.MarkupDocument, guard string) (string, bool) {
	if !child.IsIntrinsic || child.HasSpreadAttributes || child.TagName == "slot" || child.TagName == "template" ||
		template.HasAttribute(child, "hidden") || template.HasAttribute(child, "inert") || template.IsHiddenFromAssistiveTechnology(child) ||
		styleMayHide(child) || hiddenByClass(child) || bindsHiddenClass(child, document) {
		return "", false
	}
	tag := angularOpeningTag.FindString(template.TextFrom(document, child.Line, child.Column))
	if unprovenRender.MatchString(tag) {
		return "", false
	}
	conditions := renderDirective.FindAllStringSubmatch(tag, -1)
	switch {
	case len(conditions) == 0 && !child.IsConditional:
		return guard, true
	case len(conditions) != 1:
		return "", false
	}
	condition := renderGuard(conditions[0][1])
	return condition, guard == "" || guard == condition
}

func buttonActions(button *template.MarkupElement, ancestors []*template.MarkupElement, guard string, context *RuleContext) []branchAction {
	document := context.Document
	click := template.AttributeNamed(button, "onclick")
	// Without .stop the button's click also reaches the row, which would run the action a second time.
	if click == nil || hasOtherEvent(button, click) || !vueStoppedClick.MatchString(template.TextFrom(document, click.Line, click.Column)) ||
		!independentControl(button, ancestors) {
		return nil
	}
	written := strings.TrimSpace(handlerSource(document, click))
	actions := []branchAction{{guard, handlerCalls(written)}}
	if named := namedHandler.FindStringSubmatch(written); named != nil {
		if body := handlerStatements(context, named[1]); body != "" {
			actions = append(actions, branchAction{guard, handlerCalls(body)})
		}
	}
	return slices.DeleteFunc(actions, func(action branchAction) bool { return action.calls == "" })
}
