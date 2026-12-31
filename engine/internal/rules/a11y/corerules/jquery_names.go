package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Translation scripts name controls with jQuery, as in `$('#save').attr('title', text)`, inside a function that another
// script calls as the page loads. The proof follows that chain of unconditional calls up to the page.

const jqueryNameReason = "A script of this page gives this element its title or label as the page loads. Check the value it writes."

// How many calls may lie between the write and the page.
const maxLoadChain = 4

// Pages without a build step link one script per module, far more than other readers of page scripts follow.
const maxChainScripts = 80

var jqueryNamedRules = []string{"a11y-button-missing-name", "a11y-missing-form-label"}

var jqueryFunctions = []string{"$", "jQuery"}

// chainScript is one linked script of the page, parsed only when a question mentions it.
type chainScript struct {
	source writerSource
	tag    *template.MarkupElement
}

// loadChain asks whether code runs as the page loads, for one element that has to exist by then.
type loadChain struct {
	context *RuleContext
	element *template.MarkupElement
	scripts []*chainScript
}

// namedByJqueryOnLoad is true when a linked script writes a title or label to the element's id as the page loads, and
// none takes it away.
func namedByJqueryOnLoad(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	id, _ := template.StaticAttributeText(element, "id")
	if id == "" || context.FileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) ||
		!ownHooks(element, document)["#"+id] {
		return false
	}
	scripts := document.Memo(chainScriptsKey{}, func() any { return readChainScripts(context) }).([]*chainScript)
	chain := loadChain{context, element, scripts}
	written, cleared := false, false
	for _, script := range scripts {
		root := script.parsed(context, "#"+id)
		if root == nil {
			continue
		}
		walkNodes(root, func(node *ast.Node) {
			switch jqueryNameWrite(node, "#"+id) {
			case clearsName:
				cleared = true
			case givesName:
				written = written || chain.runs(node, script, false, maxLoadChain)
			}
		})
	}
	return written && !cleared
}

type chainScriptsKey struct{}

func readChainScripts(context *RuleContext) []*chainScript {
	var scripts []*chainScript
	for _, element := range template.WalkElements(context.Document.Roots) {
		if element.TagName != "script" || len(scripts) == maxChainScripts {
			continue
		}
		path := linkedScript(context.FileSystem, context.Document.File, element)
		if path == "" {
			continue
		}
		if text, err := system.ReadBoundedSource(context.FileSystem, path, "Page script"); err == nil {
			scripts = append(scripts, &chainScript{writerSource{path: path, text: text}, element})
		}
	}
	return scripts
}

// parsed is the script's tree when its text mentions the words and it parses.
func (script *chainScript) parsed(context *RuleContext, words string) *ast.Node {
	if !strings.Contains(script.source.text, words) {
		return nil
	}
	if script.source.script == nil {
		script.source.script = readPageScript(context.FileSystem, script.source.path)
		if script.source.script == nil {
			script.source.script = &pageScript{}
		}
	}
	return script.source.script.root
}

// finds is true when the element exists by the time the script runs.
func (script *chainScript) finds(element *template.MarkupElement) bool {
	kind, _ := template.StaticAttributeText(script.tag, "type")
	return kind == "module" || template.HasAttribute(script.tag, "defer") || script.tag.Line > element.Line ||
		script.tag.Line == element.Line && script.tag.Column > element.Column
}

type nameChange int

const (
	leavesName nameChange = iota
	givesName
	clearsName
)

// jqueryNameWrite reads `$(selector).attr('title', value)` and `$(selector).removeAttr('title')`.
func jqueryNameWrite(node *ast.Node, selector string) nameChange {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.AsCallExpression().Expression) {
		return leavesName
	}
	call := node.AsCallExpression()
	arguments := call.Arguments.Nodes
	if len(arguments) == 0 || !slices.Contains(namingAttributeNames, literalText(arguments[0])) ||
		!looksUpWithJquery(call.Expression.AsPropertyAccessExpression().Expression, selector) {
		return leavesName
	}
	switch method := scriptCalledName(call); {
	case method == "removeAttr", method == "attr" && len(arguments) == 2 && !mayHoldText(arguments[1]):
		return clearsName
	case method == "attr" && len(arguments) == 2 && !passesBy(arguments[1]):
		return givesName
	}
	return leavesName
}

func looksUpWithJquery(receiver *ast.Node, selector string) bool {
	if !ast.IsCallExpression(receiver) {
		return false
	}
	lookup := receiver.AsCallExpression()
	return ast.IsIdentifier(lookup.Expression) && slices.Contains(jqueryFunctions, lookup.Expression.Text()) &&
		len(lookup.Arguments.Nodes) == 1 && literalText(lookup.Arguments.Nodes[0]) == selector
}

// runs is true for a statement that no condition keeps from running, at the top of a script or in a function that the
// page or such a statement calls. parsed tells that this happens after the whole page is there.
func (chain *loadChain) runs(node *ast.Node, script *chainScript, parsed bool, depth int) bool {
	for ; node.Parent != nil; node = node.Parent {
		switch parent := node.Parent; {
		case ast.IsFunctionLike(parent):
			return !returnsEarly(parent.Body(), node.Pos()) && chain.functionRuns(parent, script, parsed, depth)
		case parent.Kind != ast.KindExpressionStatement && parent.Kind != ast.KindBlock && parent.Kind != ast.KindSourceFile:
			return false
		}
	}
	return parsed || script.finds(chain.element)
}

func (chain *loadChain) functionRuns(function *ast.Node, script *chainScript, parsed bool, depth int) bool {
	if isPageReadyCallback(function) {
		return chain.runs(function.Parent, script, true, depth)
	}
	name := calledAs(function)
	if name == "" || depth == 0 || !chain.definesOnce(name) {
		return false
	}
	// Only its own script can call a function that is local to another one.
	isLocal := !strings.Contains(name, ".") && ast.FindAncestor(function.Parent, ast.IsFunctionLike) != nil
	if !isLocal && loadHandlerCalls(chain.context.Document, name) {
		return true
	}
	last := name[strings.LastIndex(name, ".")+1:]
	for _, caller := range chain.scripts {
		root := caller.parsed(chain.context, last+"(")
		if root == nil || isLocal && caller != script {
			continue
		}
		called := false
		walkNodes(root, func(node *ast.Node) {
			called = called || ast.IsCallExpression(node) && propertyChain(node.AsCallExpression().Expression) == name &&
				chain.runs(node, caller, parsed, depth-1)
		})
		if called {
			return true
		}
	}
	return false
}

type functionDefinitionsKey struct{ name string }

// definesOnce is false for a name that several functions of the page's scripts have, as a call may mean any of them.
func (chain *loadChain) definesOnce(name string) bool {
	return chain.context.Document.Memo(functionDefinitionsKey{name}, func() any {
		definitions := 0
		for _, script := range chain.scripts {
			root := script.parsed(chain.context, name[strings.LastIndex(name, ".")+1:])
			if root == nil {
				continue
			}
			walkNodes(root, func(node *ast.Node) {
				if ast.IsFunctionLike(node) && calledAs(node) == name {
					definitions++
				}
			})
		}
		return definitions == 1
	}).(bool)
}

// calledAs is the name calls use for a declared function or one assigned to a variable or member.
func calledAs(function *ast.Node) string {
	switch {
	case ast.IsFunctionDeclaration(function):
		if name := function.Name(); name != nil {
			return name.Text()
		}
	case ast.IsVariableDeclaration(function.Parent):
		return propertyChain(function.Parent.Name())
	case ast.IsBinaryExpression(function.Parent) && function.Parent.AsBinaryExpression().Right == function:
		return propertyChain(function.Parent.AsBinaryExpression().Left)
	}
	return ""
}

// isPageReadyCallback reads `$(fn)`, `$(document).ready(fn)` and the listener for the page's load. Other objects, such as
// a picture or a player, have a `load` and a `ready` of their own.
func isPageReadyCallback(function *ast.Node) bool {
	if !ast.IsCallExpression(function.Parent) {
		return false
	}
	call := function.Parent.AsCallExpression()
	arguments := call.Arguments.Nodes
	if ast.IsIdentifier(call.Expression) && slices.Contains(jqueryFunctions, call.Expression.Text()) {
		return len(arguments) == 1
	}
	if !ast.IsPropertyAccessExpression(call.Expression) {
		return false
	}
	receiver := call.Expression.AsPropertyAccessExpression().Expression
	switch scriptCalledName(call) {
	case "ready":
		return len(arguments) == 1 && ast.IsCallExpression(receiver) && slices.Contains(jqueryFunctions, scriptCalledName(receiver.AsCallExpression()))
	case "addEventListener":
		return len(arguments) >= 2 && arguments[1] == function && slices.Contains(pageLoadEvents, literalText(arguments[0])) &&
			slices.Contains(pageObjects, propertyChain(receiver))
	}
	return false
}

// loadHandlerCalls is true when a statement of the `onload` of the page's body is a call of the name.
func loadHandlerCalls(document *template.MarkupDocument, name string) bool {
	call := regexp.MustCompile(`^\s*(?:javascript:\s*)?(?:window\.)?` + regexp.QuoteMeta(name) + `\s*\([^()]*\)\s*$`)
	return slices.ContainsFunc(template.WalkElements(document.Roots), func(element *template.MarkupElement) bool {
		handler, _ := template.StaticAttributeText(element, "onload")
		return element.TagName == "body" && slices.ContainsFunc(strings.Split(handler, ";"), call.MatchString)
	})
}
