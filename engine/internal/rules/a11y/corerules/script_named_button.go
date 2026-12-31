package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const scriptNamedButtonReason = "A script of this page finds this button by its id, class or tag and writes its text or label when the page loads. Check the value it writes."

// The properties and attributes whose value becomes the name of a button. innerHTML may hold only an icon.
var namingAttributeNames = []string{"title", "aria-label"}

// Calls that run the callback they are given as the page loads, not when the visitor acts.
var loadCallbackTakers = []string{"then", "finally", "forEach", "setTimeout", "setInterval", "requestAnimationFrame", "$", "jQuery",
	"ready", "onReady", "whenReady", "onload", "onLoad", "onloaded", "onLoaded"}

var pageLoadEvents = []string{"DOMContentLoaded", "load"}
var pageObjects = []string{"window", "self", "globalThis", "document"}

type pageScriptsKey struct{}

type hookCountsKey struct{}

// namedByPageScript is true when a script the page loads writes a name into the button it looks up by id, by a class
// that no other element has, or by its tag on a page with one button.
func namedByPageScript(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if context.FileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) {
		return false
	}
	hooks := ownHooks(element, document)
	if len(hooks) == 0 {
		return false
	}
	scripts := document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript)
	named := false
	for _, script := range scripts {
		if !mentionsHook(script.source, hooks) {
			continue
		}
		writes, clears := script.read().namesGivenTo(hooks, script.runsBefore(element))
		if clears {
			return false
		}
		named = named || writes
	}
	return named
}

// read indexes the script on first use.
func (script *pageScript) read() *scriptReading {
	if script.reading == nil {
		script.reading = newScriptReading(script.root)
		script.reading.calledByHost = strings.Contains(script.source, "webkit.messageHandlers.controller")
	}
	return script.reading
}

// ownHooks are the selectors that find this element and no other: a second holder would be the one a script finds.
func ownHooks(element *template.MarkupElement, document *template.MarkupDocument) map[string]bool {
	counts := document.Memo(hookCountsKey{}, func() any {
		counts := map[string]int{}
		for _, other := range template.WalkElements(document.Roots) {
			for _, hook := range hooksOf(other) {
				counts[hook]++
			}
		}
		return counts
	}).(map[string]int)
	own := map[string]bool{}
	for _, hook := range hooksOf(element) {
		if counts[hook] == 1 {
			own[hook] = true
		}
	}
	return own
}

func hooksOf(element *template.MarkupElement) []string {
	var hooks []string
	if id, written := template.StaticAttributeText(element, "id"); written && id != "" {
		hooks = append(hooks, "#"+id)
	}
	classes, _ := template.StaticAttributeText(element, "class")
	for _, class := range strings.Fields(classes) {
		hooks = append(hooks, "."+class)
	}
	if element.TagName == "button" {
		hooks = append(hooks, "button")
	}
	return hooks
}

func mentionsHook(source string, hooks map[string]bool) bool {
	for hook := range hooks {
		if strings.Contains(source, strings.TrimLeft(hook, "#.")) {
			return true
		}
	}
	return false
}

// runsBefore is true for a script that finishes before the parser reaches the element.
func (script *pageScript) runsBefore(element *template.MarkupElement) bool {
	return !script.deferred && (script.line < element.Line || script.line == element.Line && script.column < element.Column)
}

type pageScript struct {
	line, column int
	deferred     bool
	path, source string
	root         *ast.Node
	// reading is made on first use and serves every button of the page.
	reading *scriptReading
}

func readPageScripts(context *RuleContext) []*pageScript {
	var scripts []*pageScript
	for _, element := range template.WalkElements(context.Document.Roots) {
		if element.TagName != "script" || len(scripts) == maxPageScripts {
			continue
		}
		path := linkedScript(context.FileSystem, context.Document.File, element)
		if script := readPageScript(context.FileSystem, path); script != nil {
			kind, _ := template.StaticAttributeText(element, "type")
			script.line, script.column = element.Line, element.Column
			script.deferred = kind == "module" || template.AttributeNamed(element, "defer") != nil || template.AttributeNamed(element, "async") != nil
			scripts = append(scripts, script)
		}
	}
	// A preload script runs before the page is parsed, so it keeps the position before every element.
	if preload := readPageScript(context.FileSystem, electronPreload(context)); preload != nil {
		scripts = append(scripts, preload)
	}
	return scripts
}

// readPageScript is nil for no path and for a script that cannot be read or parsed.
func readPageScript(fileSystem vfs.FS, path string) *pageScript {
	if path == "" {
		return nil
	}
	source, err := system.ReadBoundedSource(fileSystem, path, "Page script")
	if err != nil {
		return nil
	}
	kind := core.ScriptKindJS
	if strings.EqualFold(tspath.GetAnyExtensionFromPath(path, nil, false), ".ts") {
		kind = core.ScriptKindTS
	}
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/page-script", Path: tspath.Path("/page-script")}, source, kind)
	if parsed == nil || len(parsed.Diagnostics()) != 0 {
		return nil
	}
	return &pageScript{path: path, source: source, root: parsed.AsNode()}
}

// scriptReading indexes one script: what each name is bound to, where it is mentioned and what may write a name.
type scriptReading struct {
	bindings   map[string]int
	reassigned map[string]bool
	lookups    map[string]*ast.Node
	blanks     map[string]bool
	mentions   map[string][]*ast.Node
	writes     []nameWrite
	// label is the value of the write whose callers are being followed, hooks the selectors of the element asked about.
	label *ast.Node
	hooks map[string]bool
	// helpers are the script's own shorthands; helperHooks the element each call of a writing one names.
	helpers     scriptHelpers
	helperHooks map[*ast.Node]string
	// calledByHost: the application around a Safari extension calls the script's `show`, as Apple's template does.
	calledByHost bool
}

type nameWrite struct {
	expression, target, value *ast.Node
	// slot is what carries the name; a removal has no value.
	slot string
}

// The content of a button, as opposed to its naming attributes.
const contentSlot = "content"

var propertySlots = map[string]string{"textContent": contentSlot, "innerText": contentSlot, "title": "title", "ariaLabel": "aria-label"}

var innerMarkupTag = regexp.MustCompile(`<[^>]*>`)

func newScriptReading(root *ast.Node) *scriptReading {
	reading := &scriptReading{bindings: map[string]int{}, reassigned: map[string]bool{}, lookups: map[string]*ast.Node{}, blanks: map[string]bool{}, mentions: map[string][]*ast.Node{},
		helpers: newScriptHelpers(), helperHooks: map[*ast.Node]string{}}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		reading.index(node)
		node.ForEachChild(visit)
		return false
	}
	visit(root)
	reading.addHelperWrites()
	return reading
}

func (reading *scriptReading) index(node *ast.Node) {
	switch {
	case ast.IsIdentifier(node):
		reading.mentions[node.Text()] = append(reading.mentions[node.Text()], node)
	case ast.IsVariableDeclaration(node) || node.Kind == ast.KindParameter || ast.IsBindingElement(node) || ast.IsFunctionDeclaration(node):
		name := node.Name()
		if name == nil || !ast.IsIdentifier(name) {
			return
		}
		reading.bindings[name.Text()]++
		reading.helpers.index(name.Text(), node)
		if ast.IsVariableDeclaration(node) {
			if initial := node.AsVariableDeclaration().Initializer; initial != nil && !mayHoldText(initial) {
				reading.blanks[name.Text()] = true
			}
			if initial := node.AsVariableDeclaration().Initializer; initial != nil && ast.IsCallExpression(initial) {
				reading.lookups[name.Text()] = initial
			}
		}
	case ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
		binary := node.AsBinaryExpression()
		if ast.IsIdentifier(binary.Left) {
			reading.reassigned[binary.Left.Text()] = true
			if !mayHoldText(binary.Right) {
				reading.blanks[binary.Left.Text()] = true
			}
		} else if ast.IsPropertyAccessExpression(binary.Left) {
			target, property := binary.Left.AsPropertyAccessExpression().Expression, binary.Left.Name().Text()
			if slot, naming := propertySlots[property]; naming {
				reading.writes = append(reading.writes, nameWrite{node, target, binary.Right, slot})
			} else if property == "innerHTML" && strings.TrimSpace(innerMarkupTag.ReplaceAllString(literalText(binary.Right), "")) == "" {
				reading.writes = append(reading.writes, nameWrite{node, target, nil, contentSlot})
			}
		}
	case ast.IsCallExpression(node):
		call := node.AsCallExpression()
		if ast.IsIdentifier(call.Expression) {
			reading.helpers.calls = append(reading.helpers.calls, node)
		}
		if !ast.IsPropertyAccessExpression(call.Expression) {
			return
		}
		target, arguments := call.Expression.AsPropertyAccessExpression().Expression, call.Arguments.Nodes
		switch method := scriptCalledName(call); {
		case method == "setAttribute" && len(arguments) == 2 && slices.Contains(namingAttributeNames, literalText(arguments[0])):
			reading.writes = append(reading.writes, nameWrite{node, target, arguments[1], literalText(arguments[0])})
		case method == "removeAttribute" && len(arguments) == 1 && slices.Contains(namingAttributeNames, literalText(arguments[0])):
			reading.writes = append(reading.writes, nameWrite{node, target, nil, literalText(arguments[0])})
		case method == "replaceChildren":
			reading.writes = append(reading.writes, nameWrite{node, target, nil, contentSlot})
		}
	}
}

// elementHook is the selector of the element an expression stands for, "" when that is not certain.
func (reading *scriptReading) elementHook(target *ast.Node) string {
	// A `document` of the script's own is that of a frame or another window.
	if reading.bindings["document"] > 0 || reading.reassigned["document"] {
		return ""
	}
	if hook, named := reading.helperHooks[target]; named {
		return hook
	}
	if !ast.IsIdentifier(target) {
		return reading.lookedUp(target)
	}
	name := target.Text()
	if reading.bindings[name] != 1 || reading.reassigned[name] || reading.lookups[name] == nil {
		return ""
	}
	return reading.lookedUp(reading.lookups[name])
}

// namesGivenTo tells whether the script names the element as the page loads, and whether it ever empties that name.
func (reading *scriptReading) namesGivenTo(hooks map[string]bool, early bool) (names, clears bool) {
	reading.hooks = hooks
	named, removed := map[string]bool{}, map[string]bool{}
	for _, write := range reading.writes {
		reading.label = write.value
		switch {
		case !hooks[reading.elementHook(write.target)]:
		case write.value == nil:
			removed[write.slot] = true
		case !mayHoldText(write.value) || ast.IsIdentifier(write.value) && reading.blanks[write.value.Text()]:
			return false, true
		// The element does not exist yet for what a script does at once, above it in the page.
		case early && ast.FindAncestor(write.expression, ast.IsFunctionLike) == nil:
		case reading.alwaysReached(write.expression) && reading.runsOnLoad(write.expression, map[*ast.Node]bool{}):
			named[write.slot] = true
		}
	}
	for slot := range named {
		names = names || !removed[slot]
	}
	return names, false
}

func scriptCalledName(call *ast.CallExpression) string {
	switch {
	case ast.IsIdentifier(call.Expression):
		return call.Expression.Text()
	case ast.IsPropertyAccessExpression(call.Expression):
		return call.Expression.Name().Text()
	}
	return ""
}

func literalText(node *ast.Node) string {
	if ast.IsStringLiteralLike(node) {
		return node.Text()
	}
	return ""
}

// mayHoldText is false for a value that is written empty, or falls back to empty.
func mayHoldText(value *ast.Node) bool {
	switch {
	case ast.IsStringLiteralLike(value):
		return strings.TrimSpace(value.Text()) != ""
	case value.Kind == ast.KindNullKeyword || ast.IsIdentifier(value) && value.Text() == "undefined":
		return false
	case value.Kind == ast.KindConditionalExpression:
		conditional := value.AsConditionalExpression()
		return mayHoldText(conditional.WhenTrue) && mayHoldText(conditional.WhenFalse)
	case ast.IsBinaryExpression(value):
		operator := value.AsBinaryExpression().OperatorToken.Kind
		return operator != ast.KindBarBarToken && operator != ast.KindQuestionQuestionToken && operator != ast.KindAmpersandAmpersandToken ||
			mayHoldText(value.AsBinaryExpression().Right)
	}
	return true
}

// alwaysReached is true when each run of the enclosing function gets to the write: no condition, loop or earlier return.
func (reading *scriptReading) alwaysReached(write *ast.Node) bool {
	return reading.reachedFrom(nil, write)
}

// reachedFrom is alwaysReached for the part of a function that starts at from; nil stands for the whole function.
func (reading *scriptReading) reachedFrom(from, write *ast.Node) bool {
	node := write
	for ; node != from && node.Parent != nil && !ast.IsFunctionLike(node.Parent); node = node.Parent {
		switch parent := node.Parent; parent.Kind {
		case ast.KindExpressionStatement, ast.KindBlock, ast.KindSourceFile:
		case ast.KindTryStatement:
			if node == parent.AsTryStatement().CatchClause {
				return false
			}
		case ast.KindIfStatement:
			branches := parent.AsIfStatement()
			// `if (button)` only asks whether the button is there.
			if node == branches.ThenStatement && branches.ElseStatement == nil && reading.hooks[reading.elementHook(branches.Expression)] {
				continue
			}
			if !reading.writesWithin(branches.ThenStatement) || !reading.writesWithin(branches.ElseStatement) {
				return false
			}
		default:
			return false
		}
	}
	return (from == nil || node == from) && !returnsEarly(node, write.Pos())
}

func (reading *scriptReading) writesWithin(branch *ast.Node) bool {
	return branch != nil && slices.ContainsFunc(reading.writes, func(write nameWrite) bool {
		return write.value != nil && write.expression.Pos() >= branch.Pos() && write.expression.End() <= branch.End() && reading.hooks[reading.elementHook(write.target)] &&
			reading.reachedFrom(branch, write.expression)
	})
}

func returnsBefore(body *ast.Node, position int) bool {
	found := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Pos() >= position || ast.IsFunctionLike(node) {
			return false
		}
		found = found || node.Kind == ast.KindReturnStatement && node.End() <= position
		node.ForEachChild(visit)
		return false
	}
	body.ForEachChild(visit)
	return found
}

// mayBeSkipped is true when a run of the enclosing function can pass the call that starts function by. An `if` whose
// branches both name it, such as the readyState idiom, still starts it, and so does a guard on the object the label is
// read from.
func (reading *scriptReading) mayBeSkipped(call, function *ast.Node) bool {
	node := call
	for ; node.Parent != nil && !ast.IsFunctionLike(node.Parent); node = node.Parent {
		switch parent := node.Parent; parent.Kind {
		case ast.KindIfStatement:
			branches := parent.AsIfStatement()
			if node != branches.Expression && !(mentionsName(branches.ThenStatement, function) && mentionsName(branches.ElseStatement, function)) &&
				!(node == branches.ThenStatement && readsFrom(reading.label, propertyChain(branches.Expression))) {
				return true
			}
		case ast.KindConditionalExpression:
			if node != parent.AsConditionalExpression().Condition {
				return true
			}
		case ast.KindBinaryExpression:
			binary := parent.AsBinaryExpression()
			switch binary.OperatorToken.Kind {
			case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
				if node == binary.Right {
					return true
				}
			}
		case ast.KindCaseClause, ast.KindDefaultClause, ast.KindCatchClause, ast.KindForStatement, ast.KindForInStatement,
			ast.KindForOfStatement, ast.KindWhileStatement:
			return true
		}
	}
	// The default of a parameter is evaluated only when the caller leaves it out.
	return ast.IsParameterDeclaration(node) || returnsEarly(node, call.Pos())
}

// propertyChain is "app.labels" for that expression, "" for anything but names and their members.
func propertyChain(node *ast.Node) string {
	switch {
	case ast.IsIdentifier(node):
		return node.Text()
	case ast.IsPropertyAccessExpression(node):
		if owner := propertyChain(node.AsPropertyAccessExpression().Expression); owner != "" {
			return owner + "." + node.Name().Text()
		}
	}
	return ""
}

// readsFrom is true when the value reads a member of the object that the chain names.
func readsFrom(value *ast.Node, chain string) bool {
	if value == nil || chain == "" {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		return ast.IsPropertyAccessExpression(node) && propertyChain(node.AsPropertyAccessExpression().Expression) == chain ||
			node.ForEachChild(visit)
	}
	return visit(value)
}

func mentionsName(branch, name *ast.Node) bool {
	if branch == nil || !ast.IsIdentifier(name) {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && node.Text() == name.Text() || node.ForEachChild(visit)
	}
	return visit(branch)
}

// runsOnLoad is true when the node runs without the visitor doing anything.
func (reading *scriptReading) runsOnLoad(node *ast.Node, visited map[*ast.Node]bool) bool {
	for ; node.Parent != nil; node = node.Parent {
		if ast.IsFunctionLike(node) {
			return reading.functionRunsOnLoad(node, visited)
		}
		if node.Kind == ast.KindCatchClause {
			return false
		}
	}
	return true
}

func (reading *scriptReading) functionRunsOnLoad(function *ast.Node, visited map[*ast.Node]bool) bool {
	if visited[function] {
		return false
	}
	visited[function] = true
	var name *ast.Node
	switch {
	case ast.IsFunctionDeclaration(function):
		name = function.Name()
	case ast.IsVariableDeclaration(function.Parent):
		name = function.Parent.Name()
	default:
		return reading.startsOnLoad(function, visited)
	}
	if name == nil || !ast.IsIdentifier(name) {
		return false
	}
	if reading.calledByHost && name.Text() == hostEntry && calledOnlyFromOutside(function, reading.mentions[name.Text()]) {
		return true
	}
	return slices.ContainsFunc(reading.mentions[name.Text()], func(mention *ast.Node) bool {
		return mention != name && reading.startsOnLoad(mention, visited)
	})
}

// startsOnLoad is true when the function the expression stands for is called, or handed to a caller that runs it, as the
// page loads.
func (reading *scriptReading) startsOnLoad(function *ast.Node, visited map[*ast.Node]bool) bool {
	for function.Parent.Kind == ast.KindParenthesizedExpression {
		function = function.Parent
	}
	parent := function.Parent
	switch {
	case ast.IsCallExpression(parent):
		call := parent.AsCallExpression()
		return (call.Expression == function || runsGivenCallback(call, function)) && !reading.mayBeSkipped(parent, function) && reading.runsOnLoad(parent, visited)
	case ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == function:
		return assignsLoadHandler(parent.AsBinaryExpression().Left) && !reading.mayBeSkipped(parent, function) && reading.runsOnLoad(parent, visited)
	}
	return false
}

func runsGivenCallback(call *ast.CallExpression, callback *ast.Node) bool {
	name := scriptCalledName(call)
	switch name {
	case "addEventListener":
		return len(call.Arguments.Nodes) > 0 && (slices.Contains(pageLoadEvents, literalText(call.Arguments.Nodes[0])) || isHandshake(callback)) &&
			(!ast.IsPropertyAccessExpression(call.Expression) || isPageObject(call.Expression.AsPropertyAccessExpression().Expression))
	case "then":
		// The second callback of `then` runs only after a failure.
		return len(call.Arguments.Nodes) > 0 && call.Arguments.Nodes[0] == callback
	}
	return slices.Contains(loadCallbackTakers, name)
}

// isPageObject is true for the window, the document and its body, which load with the page.
func isPageObject(object *ast.Node) bool {
	if ast.IsPropertyAccessExpression(object) {
		return object.Name().Text() == "body" && isPageObject(object.AsPropertyAccessExpression().Expression)
	}
	return ast.IsIdentifier(object) && slices.Contains(pageObjects, object.Text())
}

func assignsLoadHandler(target *ast.Node) bool {
	if ast.IsPropertyAccessExpression(target) {
		// A reader or request fires its own `load` only after something starts it.
		if !isPageObject(target.AsPropertyAccessExpression().Expression) {
			return false
		}
		target = target.Name()
	}
	return ast.IsIdentifier(target) && (target.Text() == "onload" || target.Text() == "onreadystatechange")
}
