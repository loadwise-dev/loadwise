package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	overrideReason    = "This method overrides one of its base class, which fixes the parameters and their order."
	constructorReason = "The class that receives this callback calls it, so the parameters and their order are not this function's to change."
	listenerReason    = "This function listens to an event of the desktop framework, which decides the parameters and their order."
	// The handler may add parameters of its own after the ones the library passes.
	libraryListenerReason = "This function listens to a library's event, which decides the leading parameters and their order."
	dependencyListReason  = "A list beside this function names one value for each parameter, and the code that reads the list passes them in that order. No call site can mix them up."
)

var (
	inheritedDocumentation = jsre.MustCompile(`@(?:inheritdoc|override)\b`, "i")
	listenerMethods        = jskit.NewSet("on", "once", "addListener")
	// Electron events that hand over many positional arguments. A project can regroup the arguments of its own events.
	frameworkEvents = jskit.NewSet("certificate-error", "did-fail-load", "did-fail-provisional-load", "did-frame-navigate",
		"did-start-navigation", "did-redirect-navigation", "console-message")
	// The SSH client's challenge prompt, an event name no other library uses.
	libraryEvents = jskit.NewSet("keyboard-interactive")
	// Names under which dependency injectors read the list of what a function asks for.
	dependencyListNames = jskit.NewSet("deps", "dependencies", "inject", "$inject")
	moduleLoaders       = jskit.NewSet("define", "require", "requirejs")
)

// dictatedSignatureContext is for a function whose parameters somebody else decides: a base class, the constructor
// that receives it, or the reader of a dependency list. An options object cannot be introduced at such a function.
func dictatedSignatureContext(source *ast.SourceFile, node *ast.Node) string {
	switch {
	case overridesBaseMethod(source, node):
		return overrideReason
	case matchesDependencyList(source, node):
		return dependencyListReason
	case passedToConstructor(node):
		return constructorReason
	case listensToEvent(source, node, frameworkEvents):
		return listenerReason
	case listensToEvent(source, node, libraryEvents):
		return libraryListenerReason
	case onlyReplaces(source, node):
		return replaceCallbackReason
	}
	return libraryCallbackContext(source, node)
}

func overridesBaseMethod(source *ast.SourceFile, node *ast.Node) bool {
	if !ast.IsMethodDeclaration(node) || !ast.IsClassLike(tsx.Parent(node)) || ast.GetExtendsHeritageClauseElement(tsx.Parent(node)) == nil {
		return false
	}
	return tsx.HasModifier(node, ast.KindOverrideKeyword) || documentedAsInherited(source, node) || forwardsEveryParameterToSuper(node)
}

func documentedAsInherited(source *ast.SourceFile, node *ast.Node) bool {
	text := source.Text()
	for comment := range scanner.GetLeadingCommentRanges(nil, text, node.Pos()) {
		if inheritedDocumentation.Test(text[comment.Pos():comment.End()]) {
			return true
		}
	}
	return false
}

// forwardsEveryParameterToSuper finds `super.same(a, b, c)` with the method's own parameters in their own order.
func forwardsEveryParameterToSuper(method *ast.Node) bool {
	parameters := tsx.Parameters(method)
	return maintanalysis.SearchNodes(method.Body(), func(node *ast.Node) model.WalkStep {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
			return model.WalkStepContinue
		}
		callee := node.Expression()
		if callee.Expression().Kind != ast.KindSuperKeyword || !ast.IsIdentifier(method.Name()) || callee.Name().Text() != method.Name().Text() {
			return model.WalkStepContinue
		}
		arguments := tsx.Arguments(node)
		if len(arguments) != len(parameters) {
			return model.WalkStepContinue
		}
		for index, argument := range arguments {
			name := parameters[index].Name()
			if !ast.IsIdentifier(name) || !ast.IsIdentifier(argument) || argument.Text() != name.Text() {
				return model.WalkStepContinue
			}
		}
		return model.WalkStepStop
	})
}

func isInlineFunction(node *ast.Node) bool {
	return ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)
}

// passedToConstructor is for `new Strategy(options, async (request, token, ...) => {})`. A plain call is left out:
// `useCallback(fn)` and `debounce(fn)` hand back a function that the project itself calls with these parameters.
func passedToConstructor(node *ast.Node) bool {
	return isInlineFunction(node) && ast.IsNewExpression(tsx.Parent(node)) && slices.Contains(tsx.Arguments(tsx.Parent(node)), node)
}

// listensToEvent is for `app.on('certificate-error', (event, contents, ...) => {})`, and for a function that is declared
// under a name and registered by it.
func listensToEvent(source *ast.SourceFile, node *ast.Node, events *jskit.Set[string]) bool {
	return isInlineFunction(node) && registersListener(tsx.Parent(node), node, events) || registeredByName(source, node, events)
}

func registersListener(call, listener *ast.Node, events *jskit.Set[string]) bool {
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	callee, arguments := call.Expression(), tsx.Arguments(call)
	return ast.IsPropertyAccessExpression(callee) && listenerMethods.Has(callee.Name().Text()) &&
		len(arguments) == 2 && ast.IsStringLiteralLike(arguments[0]) && events.Has(arguments[0].Text()) && arguments[1] == listener
}

// matchesDependencyList finds one entry for each parameter: `define(['a', 'b'], function (a, b) {})`,
// `select(a, b, c, (a, b, c) => {})`, `createSelector([a, b], (a, b) => {})` or `Panel.deps = [A, B, C]`.
func matchesDependencyList(source *ast.SourceFile, node *ast.Node) bool {
	count := len(tsx.Parameters(node))
	if isInlineFunction(node) && ast.IsCallExpression(tsx.Parent(node)) {
		return receivesListedValues(source, tsx.Parent(node), node, count)
	}
	return ast.IsFunctionDeclaration(node) && node.Name() != nil && hasDependencyProperty(source, node.Name().Text(), count)
}

func receivesListedValues(source *ast.SourceFile, call *ast.Node, function *ast.Node, count int) bool {
	callee, arguments := call.Expression(), tsx.Arguments(call)
	index := slices.Index(arguments, function)
	if index <= 0 {
		return false
	}
	isListed := listsDependencies(arguments[index-1], count)
	if isListed && index == 1 && ast.IsIdentifier(callee) && strings.HasSuffix(callee.Text(), "Selector") {
		return true // options may follow the function
	}
	if index != len(arguments)-1 {
		return false
	}
	return index == count && combinesInputs(callee) && !slices.ContainsFunc(arguments, ast.IsSpreadElement) ||
		listsModules(source, callee, arguments[index-1], count)
}

// listsModules is for a list of module names before the function. A module loader passes one module for each entry and
// drops the rest, so `define(['a', 'b', 'css!page'], function (a, b) {})` still names both parameters. For another
// function a longer list proves nothing, also when the file declares its own `define`.
func listsModules(source *ast.SourceFile, callee, list *ast.Node, count int) bool {
	if !ast.IsArrayLiteralExpression(list) || slices.ContainsFunc(list.Elements(), isNotModuleName) {
		return false
	}
	extraEntries := len(list.Elements()) - count
	return extraEntries == 0 ||
		extraEntries > 0 && ast.IsIdentifier(callee) && moduleLoaders.Has(callee.Text()) && !declaresName(source, callee.Text())
}

// combinesInputs leaves out `files.add(a, b, c, function (error, file, size) {})`, where equal counts are a coincidence.
func combinesInputs(callee *ast.Node) bool {
	return ast.IsIdentifier(callee) || ast.IsPropertyAccessExpression(callee) && strings.HasSuffix(callee.Name().Text(), "Selector")
}

func isNotModuleName(entry *ast.Node) bool { return !ast.IsStringLiteralLike(entry) }

func listsDependencies(list *ast.Node, count int) bool {
	return ast.IsArrayLiteralExpression(list) && len(list.Elements()) == count && !slices.ContainsFunc(list.Elements(), ast.IsSpreadElement)
}

func hasDependencyProperty(source *ast.SourceFile, function string, count int) bool {
	return slices.ContainsFunc(tsx.Statements(source.AsNode()), func(statement *ast.Node) bool {
		if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
			return false
		}
		assignment := statement.Expression().AsBinaryExpression()
		target := assignment.Left
		return assignment.OperatorToken.Kind == ast.KindEqualsToken && ast.IsPropertyAccessExpression(target) &&
			ast.IsIdentifier(target.Expression()) && target.Expression().Text() == function &&
			dependencyListNames.Has(target.Name().Text()) && listsDependencies(assignment.Right, count)
	})
}
