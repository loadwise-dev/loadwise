package coreresource

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	socketModules    = map[string]bool{"net": true, "node:net": true, "tls": true, "node:tls": true}
	socketFactories  = map[string]bool{"connect": true, "createConnection": true}
	streamModules    = map[string]bool{"stream": true, "node:stream": true}
	busboyName       = jsre.MustCompile(`busboy$`, "i")
	listenerPosition = map[string]int{"file": 1, "upgrade": 1}
)

// opensNodeStream reports `net.connect(...)`, an imported `connect(...)` and `new PassThrough()` of node:stream.
func opensNodeStream(value *ast.Node, context *rule.Context) bool {
	if ast.IsNewExpression(value) {
		return isImportedFrom(tsx.Unreparse(value.Expression()), streamModules, context)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	name, _ := coresyntaxast.CalleeName(value, nil)
	return socketFactories[name] && isImportedFrom(tsx.Unreparse(value.Expression()), socketModules, context)
}

// isImportedFrom resolves `member` and the `namespace` of `namespace.member`.
func isImportedFrom(callee *ast.Node, modules map[string]bool, context *rule.Context) bool {
	root := sharedmisc.UnwrapExpression(callee)
	if ast.IsPropertyAccessExpression(root) {
		root = sharedmisc.UnwrapExpression(tsx.Unreparse(root.Expression()))
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(root, context.Checker, nil)
	return binding != nil && modules[binding.Module]
}

// anyHeldValue reports whether a value the variable is given matches: its initializer, or for `let` and `var` an
// assignment in the function that declares it or in a callback of that function.
func anyHeldValue(identifier *ast.Node, context *rule.Context, matches func(value *ast.Node) bool) bool {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	declaration := symbol.ValueDeclaration
	if initializer := declaration.Initializer(); initializer != nil && matches(sharedmisc.UnwrapExpression(tsx.Unreparse(initializer))) {
		return true
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			target := tsx.Unreparse(node.AsBinaryExpression().Left)
			if ast.IsIdentifier(target) && target.Text() == identifier.Text() &&
				matches(sharedmisc.UnwrapExpression(tsx.Unreparse(node.AsBinaryExpression().Right))) &&
				context.Checker.GetSymbolAtLocation(target) == symbol {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(perfmisc.FunctionBody(declaration))
}

// `let output = null; ... output = fs.createWriteStream(path); file.pipe(output)`.
func holdsAssignedStream(identifier *ast.Node, context *rule.Context) bool {
	return anyHeldValue(identifier, context, func(value *ast.Node) bool {
		return isStreamFactoryCall(value) || opensNodeStream(value, context)
	})
}

// `const upstream = http.request(url).on("error", next)`: registration returns the emitter, so the variable holds
// the stream that got the listener.
func listenerHolder(listener *ast.Node) *ast.Node {
	outer := listener
	for {
		access := tsx.Parent(outer)
		if !ast.IsPropertyAccessExpression(access) || !isMethodCall(tsx.Parent(access), errorListenerMethods) {
			break
		}
		outer = tsx.Parent(access)
	}
	declaration := tsx.Parent(outer)
	if ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) {
		return declaration.Name()
	}
	return nil
}

// isListenerStream reports the file stream busboy hands to its `file` listener and the socket an HTTP server hands
// to its `upgrade` listener.
func isListenerStream(identifier *ast.Node) bool {
	for callback := coresyntaxast.EnclosingFunction(identifier); callback != nil; callback = coresyntaxast.EnclosingFunction(callback) {
		index := parameterIndex(callback, identifier.Text())
		if index < 0 {
			continue
		}
		call := tsx.Parent(callback)
		if !isMethodCall(call, errorListenerMethods) {
			return false
		}
		event := tsx.Unreparse(tsx.Arguments(call)[0])
		if !ast.IsStringLiteralLike(event) {
			return false
		}
		position, known := listenerPosition[event.Text()]
		return known && position == index && (event.Text() == "upgrade" || isBusboy(tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression())))
	}
	return false
}

func isBusboy(emitter *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(emitter)
	if ast.IsPropertyAccessExpression(value) {
		value = value.Name()
	}
	return ast.IsIdentifier(value) && busboyName.Test(value.Text())
}

func parameterIndex(function *ast.Node, name string) int {
	for index, parameter := range tsx.Parameters(function) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == name {
			return index
		}
	}
	return -1
}

// isPromiseExecutor reports `new Promise((resolve, reject) => { output.on("error", reject) })`: an executor runs at once.
func isPromiseExecutor(function *ast.Node) bool {
	construction := tsx.Parent(function)
	if !ast.IsNewExpression(construction) {
		return false
	}
	constructor := tsx.Unreparse(construction.Expression())
	return ast.IsIdentifier(constructor) && constructor.Text() == "Promise"
}

// waitsForEvent reports `once(stream, "finish")` of node:events, which rejects when the stream reports an error.
func waitsForEvent(helper string, arguments []*ast.Node) bool {
	return helper == "once" && len(arguments) > 1 &&
		!ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) && ast.IsStringLiteralLike(tsx.Unreparse(arguments[1]))
}

func readsThis(stream *ast.Node) bool {
	return stream.Kind == ast.KindThisKeyword || tsx.ForEachChildUntil(stream, readsThis)
}

// listenedParameters lists the arguments of `logStreamErrors(source, target)` whose parameters get an error listener
// in the body of the called function.
func listenedParameters(call *ast.Node, typeChecker *checker.Checker) []int {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	helper := calledFunction(call, typeChecker)
	if helper == nil || helper.Body() == nil {
		return nil
	}
	var listened []int
	perfmisc.ForEachInScope(helper.Body(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) || !isErrorListener(node) {
			return
		}
		emitter := streamValue(tsx.Unreparse(tsx.Unreparse(node.Expression()).Expression()))
		if !ast.IsIdentifier(emitter) {
			return
		}
		if index := parameterIndex(helper, emitter.Text()); index >= 0 && index < len(arguments) {
			listened = append(listened, index)
		}
	})
	return listened
}

// calledFunction resolves a call by name to a function of the project; nil for anything else.
func calledFunction(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsFunctionDeclaration(declaration) {
		return declaration
	}
	if !ast.IsVariableDeclaration(declaration) || tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		return initializer
	}
	return nil
}
