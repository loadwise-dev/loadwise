package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Names that the scripts of a page write to selectors. The claim is only that a script writes a name into this very
// element, not when it does. A single element that a linked script looks up outside these shapes belongs to
// namedByPageScript, which also asks whether the write runs as the page loads.

// The slots that name an element of each rule. The text of a form control is not its label.
var namingSlots = map[string][]string{
	"a11y-button-missing-name": {contentSlot, "title", "aria-label"},
	"a11y-missing-form-label":  {"title", "aria-label"},
}

// A state that shows for a moment, such as after a copy or during a request, does not name the control.
var passingState = regexp.MustCompile(`(?i)^\W*(?:copied|copying|loading|saving|saved|sending|sent|processing|downloading|uploading|please wait|done|error|failed)\b|(?:\.\.\.|…)\s*$`)

type scriptWriteQuery struct {
	context *RuleContext
	element *template.MarkupElement
	slots   []string
	reader  targetReader
	source  *writerSource
	reading *scriptReading
}

// scriptWrittenNameReason says which script of the page writes a name into the element, "" when none is proven to.
func scriptWrittenNameReason(ruleID string, element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	slots := namingSlots[ruleID]
	if slots == nil || context.FileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) {
		return ""
	}
	hooks := elementWords(element)
	if len(hooks) == 0 {
		return ""
	}
	sources := writerSources(context)
	held := heldInTable(element, sources)
	query := &scriptWriteQuery{context: context, element: element, slots: slots}
	for _, source := range sources {
		if !held && !slices.ContainsFunc(hooks, func(hook string) bool { return strings.Contains(source.text, hook) }) {
			continue
		}
		query.source, query.reading = source, source.read(context.FileSystem)
		if query.reading == nil {
			continue
		}
		query.reader = targetReader{idLookups(context), query.reading}
		if query.writes() {
			return "A script of this page writes the text or label of this element (" + tspath.GetBaseFileName(source.path) +
				"); check that it does so before the element is shown."
		}
	}
	return ""
}

// elementWords are the id, classes and data attributes by which a script can name the element.
func elementWords(element *template.MarkupElement) []string {
	var words []string
	id, _ := template.StaticAttributeText(element, "id")
	classes, _ := template.StaticAttributeText(element, "class")
	words = append(words, strings.Fields(id+" "+classes)...)
	for _, attribute := range element.Attributes {
		if strings.HasPrefix(attribute.Name, "data-") {
			words = append(words, attribute.Name)
		}
	}
	return words
}

// heldInTable is true when a script of the page keeps the element's id as the value of a property.
func heldInTable(element *template.MarkupElement, sources []*writerSource) bool {
	id, _ := template.StaticAttributeText(element, "id")
	if id == "" {
		return false
	}
	return slices.ContainsFunc(sources, func(source *writerSource) bool { return keepsAsValue(source.text, id) })
}

// keepsAsValue finds the id as the literal value of a property, as in `customKey: "translateInstance"`.
func keepsAsValue(source, id string) bool {
	for _, quote := range []string{`"`, `'`} {
		literal := quote + id + quote
		for rest, before := source, ""; ; {
			found := false
			if before, rest, found = strings.Cut(rest, literal); !found {
				break
			}
			if strings.HasSuffix(strings.TrimRight(before, " \t\r\n"), ":") {
				return true
			}
		}
	}
	return false
}

func (query *scriptWriteQuery) writes() bool {
	return slices.ContainsFunc(query.reading.writes, func(write nameWrite) bool {
		if write.value == nil || !slices.Contains(query.slots, write.slot) || inPassingCode(write.expression) {
			return false
		}
		target, known := query.reader.target(write.target, 0)
		switch {
		case !known:
			return query.helperReceives(write)
		case target.parameter != nil:
			return query.source.built && query.helperNames(write, target.parameter)
		case !query.givesText(write) || !query.isStarted(write.expression):
			return false
		case target.loop != nil:
			return selectorMatches(query.element, target.selector) && writesEveryElement(write, target.loop)
		}
		return query.findsOne(target, write)
	})
}

// findsOne accepts a single lookup that namedByPageScript cannot follow: one in a built script, one by an id from a
// table, or a write in a callback of the desktop application that hosts the page.
func (query *scriptWriteQuery) findsOne(target scriptTarget, write nameWrite) bool {
	if write.slot == "title" && titlesOneState(write) {
		return false
	}
	if target.key != "" {
		id, _ := template.StaticAttributeText(query.element, "id")
		return id != "" && tableHolds(query.context, target.key, id)
	}
	if !query.source.built && hostCallback(write.expression) == nil {
		return false
	}
	if !query.source.built && !isDependency(packageManifest(query.context), "electron") {
		return false
	}
	// A lookup of one element finds the first match, so the element has to be the only one.
	return selectorMatches(query.element, target.selector) && query.onlyMatch(target.selector)
}

func (query *scriptWriteQuery) onlyMatch(selector string) bool {
	matches := 0
	for _, other := range template.WalkElements(query.context.Document.Roots) {
		if selectorMatches(other, selector) {
			matches++
		}
	}
	return matches == 1
}

// givesText is true for a value that is neither empty nor a passing state.
func (query *scriptWriteQuery) givesText(write nameWrite) bool {
	value := write.value
	if ast.IsIdentifier(value) {
		declaration := declarationOf(value)
		switch {
		case declaration == nil:
		case ast.IsParameterDeclaration(declaration) && !query.passesText(declaration):
			return false
		case ast.IsVariableDeclaration(declaration):
			if query.reading.reassigned[value.Text()] && query.reading.blanks[value.Text()] {
				return false
			}
			if initial := declaration.AsVariableDeclaration().Initializer; initial != nil {
				value = initial
			}
		}
	}
	if passesBy(value) || query.readsNothing(value, write.target) {
		return false
	}
	return mayHoldText(value) || fallsBackFromHostData(value, write.expression)
}

// passesBy looks for a passing state among the literals of the value, such as `t("copied")`.
func passesBy(value *ast.Node) bool {
	if ast.IsStringLiteralLike(value) {
		return passingState.MatchString(value.Text())
	}
	return value.ForEachChild(passesBy)
}

// fallsBackFromHostData reads `data.label || ""` in a callback of the host, where data is what the host hands over.
func fallsBackFromHostData(value, write *ast.Node) bool {
	callback := hostCallback(write)
	if callback == nil || !ast.IsBinaryExpression(value) {
		return false
	}
	left := value.AsBinaryExpression().Left
	if !ast.IsPropertyAccessExpression(left) {
		return false
	}
	owner := left.AsPropertyAccessExpression().Expression
	return ast.IsIdentifier(owner) && declarationNamed(callback.Parameters(), owner.Text()) != nil
}

var hostEvent = regexp.MustCompile(`^on[A-Z]`)

// hostCallback is the function around the node that the script hands to a bridge object of the window, as in
// `const view = window.photoView; view.onShow(data => ...)`.
func hostCallback(node *ast.Node) *ast.Node {
	return ast.FindAncestor(node, func(function *ast.Node) bool {
		if !ast.IsFunctionLike(function) || !ast.IsCallExpression(function.Parent) {
			return false
		}
		call := function.Parent.AsCallExpression()
		if !ast.IsPropertyAccessExpression(call.Expression) || !hostEvent.MatchString(scriptCalledName(call)) {
			return false
		}
		bridge := call.Expression.AsPropertyAccessExpression().Expression
		if !ast.IsIdentifier(bridge) {
			return false
		}
		declaration := declarationOf(bridge)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) {
			return false
		}
		initial := declaration.AsVariableDeclaration().Initializer
		return initial != nil && ast.IsPropertyAccessExpression(initial) &&
			propertyChain(initial.AsPropertyAccessExpression().Expression) == "window"
	})
}

// helperNames reads `name('save', text)` calls of a function that writes its second argument into the element whose id
// is its first.
func (query *scriptWriteQuery) helperNames(write nameWrite, parameter *ast.Node) bool {
	function := parameter.Parent
	name := functionName(function)
	if name == "" || !ast.IsIdentifier(write.value) {
		return false
	}
	parameters := function.Parameters()
	idAt := slices.Index(parameters, parameter)
	textAt := slices.IndexFunc(parameters, func(candidate *ast.Node) bool { return isUseOf(write.value, candidate) })
	id, _ := template.StaticAttributeText(query.element, "id")
	if id == "" || textAt < 0 {
		return false
	}
	return slices.ContainsFunc(query.reading.helpers.calls, func(node *ast.Node) bool {
		call := node.AsCallExpression()
		arguments := call.Arguments.Nodes
		return call.Expression.Text() == name && len(arguments) > max(idAt, textAt) && literalText(arguments[idAt]) == id &&
			mayHoldText(arguments[textAt]) && !passesBy(arguments[textAt]) && !inPassingCode(node) && query.isStarted(node)
	})
}

// inPassingCode is true below a failure handler and in a handler of what the visitor does.
func inPassingCode(node *ast.Node) bool {
	return ast.FindAncestor(node, func(ancestor *ast.Node) bool {
		return ancestor.Kind == ast.KindCatchClause || ast.IsFunctionLike(ancestor) && handlesVisitor(ancestor)
	}) != nil
}

func handlesVisitor(function *ast.Node) bool {
	parent := function.Parent
	switch {
	case ast.IsCallExpression(parent):
		call := parent.AsCallExpression()
		switch scriptCalledName(call) {
		case "addEventListener", "on":
			// A script may have a function of its own by this name and call it with nothing.
			return len(call.Arguments.Nodes) > 0 && !slices.Contains(pageLoadEvents, literalText(call.Arguments.Nodes[0]))
		case "catch", "click":
			return true
		}
	case ast.IsBinaryExpression(parent):
		left := parent.AsBinaryExpression().Left
		return ast.IsPropertyAccessExpression(left) && strings.HasPrefix(left.Name().Text(), "on") && left.Name().Text() != "onload"
	}
	return false
}

// writesEveryElement is true when each pass over a selection reaches the write or another write beside it, so that no
// element is left out.
func writesEveryElement(write nameWrite, loop *ast.Node) bool {
	node := write.expression
	for ; node != loop && node.Parent != nil; node = node.Parent {
		switch parent := node.Parent; {
		case parent == loop && ast.IsFunctionLike(parent):
		case parent.Kind == ast.KindExpressionStatement || ast.IsBlock(parent):
		case parent.Kind == ast.KindIfStatement:
			if !writesOnEveryPath(parent, write.target) {
				return false
			}
		default:
			return false
		}
	}
	return node == loop && !loopLeftBefore(loop, write.expression.Pos())
}

func writesOnEveryPath(statement, target *ast.Node) bool {
	switch {
	case statement == nil:
		return false
	case statement.Kind == ast.KindIfStatement:
		branches := statement.AsIfStatement()
		return writesOnEveryPath(branches.ThenStatement, target) && writesOnEveryPath(branches.ElseStatement, target)
	case ast.IsBlock(statement):
		return slices.ContainsFunc(statement.Statements(), func(inner *ast.Node) bool { return writesOnEveryPath(inner, target) })
	case statement.Kind != ast.KindExpressionStatement:
		return false
	}
	written := statement.Expression()
	switch {
	case ast.IsBinaryExpression(written):
		written = written.AsBinaryExpression().Left
	case ast.IsCallExpression(written):
		written = written.AsCallExpression().Expression
	}
	return ast.IsPropertyAccessExpression(written) && ast.IsIdentifier(target) &&
		propertyChain(written.AsPropertyAccessExpression().Expression) == target.Text()
}

// loopLeftBefore is true for a `continue`, `break` or `return` of the loop body above the position.
func loopLeftBefore(body *ast.Node, position int) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Pos() >= position || ast.IsFunctionLike(node) {
			return false
		}
		leaves := node.Kind == ast.KindContinueStatement || node.Kind == ast.KindBreakStatement || node.Kind == ast.KindReturnStatement
		return leaves && node.End() <= position || node.ForEachChild(visit)
	}
	return body.ForEachChild(visit)
}
