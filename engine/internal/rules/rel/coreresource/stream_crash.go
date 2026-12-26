package coreresource

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// endsServerWhenItFails recognises the streams whose everyday failures (a missing file, a full disk, a dropped
// connection) arrive as an `error` event that ends the process when nobody listens. Node drops such an event of an
// incoming message, which is what an HTTP client hands out, and axios adds a listener of its own to a response stream.
func endsServerWhenItFails(stream *ast.Node, context *rule.Context) bool {
	opens := func(value *ast.Node) bool { return opensFailingStream(value, context) }
	if !ast.IsIdentifier(stream) {
		return opens(stream)
	}
	return anyHeldValue(stream, context, opens) &&
		hasOnlyKnownUses(context.Checker.GetSymbolAtLocation(stream).ValueDeclaration, context)
}

func opensFailingStream(value *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(value) {
		return false
	}
	switch name, _ := coresyntaxast.CalleeName(value, nil); name {
	case "createReadStream", "createWriteStream", "fromWeb":
		return !callsProjectFunction(value, context)
	}
	return false
}

// callsProjectFunction reports a function of the project with one of these names, which may add the listener itself. An
// interface of the project counts as well: the class behind it is not visible at the call.
func callsProjectFunction(call *ast.Node, context *rule.Context) bool {
	signature := context.Checker.GetResolvedSignature(call)
	return signature != nil && signature.Declaration() != nil &&
		!ast.GetSourceFileOfNode(signature.Declaration()).IsDeclarationFile
}

// hasOnlyKnownUses reports that the code only pipes the stream, reads its members and listens to other events. A
// stream that is handed to other code, or that has another name, may get its error listener there.
func hasOnlyKnownUses(declaration *ast.Node, context *rule.Context) bool {
	return !slices.ContainsFunc(requestnode.BindingUses(declaration, context.Checker), func(use *ast.Node) bool {
		return !isKnownStreamUse(use)
	}) && !isShorthandValue(perfmisc.FunctionBody(declaration), declaration.Name().Text())
}

// keepsDestination reports that nothing else receives the destination, which `.pipe()` returns: the helper in
// `await written(request.pipe(file))` may listen for its errors.
func keepsDestination(pipe *ast.Node, context *rule.Context) bool {
	for result := pipe; ; {
		result = sharedmisc.OutermostExpression(result)
		parent := tsx.Parent(result)
		switch {
		case ast.IsExpressionStatement(parent), ast.IsArrowFunction(parent) && isPromiseExecutor(parent):
			return true
		case ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()):
			return hasOnlyKnownUses(parent, context)
		case !ast.IsPropertyAccessExpression(parent) || !isKnownStreamUse(result):
			return false
		case !isMethodCall(tsx.Parent(parent), errorListenerMethods):
			return true
		}
		// `.on("finish", done)` returns the destination once more.
		result = tsx.Parent(parent)
	}
}

// isShorthandValue finds `track({ stream })`, where the name resolves to the property instead of the variable.
func isShorthandValue(scope *ast.Node, name string) bool {
	return tsx.ForEachChildUntil(scope, func(node *ast.Node) bool {
		return ast.IsShorthandPropertyAssignment(node) && node.Name().Text() == name || isShorthandValue(node, name)
	})
}

func isKnownStreamUse(use *ast.Node) bool {
	value := sharedmisc.OutermostExpression(use)
	parent := tsx.Parent(value)
	switch parent.Kind {
	case ast.KindBinaryExpression:
		switch parent.AsBinaryExpression().OperatorToken.Kind {
		case ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken, ast.KindEqualsEqualsToken, ast.KindExclamationEqualsToken:
			return true
		case ast.KindEqualsToken:
			return tsx.Unreparse(parent.AsBinaryExpression().Left) == value
		}
	case ast.KindIfStatement, ast.KindPrefixUnaryExpression:
		return true
	case ast.KindCallExpression:
		return isMethodCall(parent, pipeMethod)
	case ast.KindPropertyAccessExpression:
		if !errorListenerMethods[parent.Name().Text()] {
			return true
		}
		call := tsx.Parent(parent)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != parent {
			return false
		}
		arguments := tsx.Arguments(call)
		return len(arguments) > 0 && ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) && !isErrorListener(call)
	}
	return false
}

// A Vite or Storybook hook and a file that reads its command line serve a developer's own machine.
func isDevelopmentServer(node *ast.Node, context *rule.Context) bool {
	if strings.Contains(system.NormalizeSlashes(context.File.FileName()), "/.storybook/") ||
		strings.Contains(context.Text, "process.argv") || strings.Contains(context.Text, "parseArgs(") ||
		sharedmisc.ClassifyExecutionContextOf(context, context.File, context.Program.TS).Runtime == sharedmisc.RuntimeCLITooling {
		return true
	}
	return isInServerHook(node) || isUsedInServerHook(node, context)
}

func isInServerHook(node *ast.Node) bool {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		if !ast.IsMethodDeclaration(ancestor) && !ast.IsPropertyAssignment(ancestor) || !ast.IsIdentifier(ancestor.Name()) {
			return false
		}
		name := ancestor.Name().Text()
		return name == "configureServer" || name == "configurePreviewServer"
	}) != nil
}

// isUsedInServerHook: `const serve = (request, response) => {...}` of the file, which the hook hands to the server.
func isUsedInServerHook(node *ast.Node, context *rule.Context) bool {
	if !strings.Contains(context.Text, "configureServer") && !strings.Contains(context.Text, "configurePreviewServer") {
		return false
	}
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		return (ast.IsFunctionDeclaration(ancestor) || ast.IsVariableDeclaration(ancestor)) && ancestor.Name() != nil &&
			slices.ContainsFunc(requestnode.BindingUses(ancestor, context.Checker), isInServerHook)
	}) != nil
}

// endsServerOnError is the proof that an unhandled stream error matters: it ends a process that serves requests.
func endsServerOnError(pipe, destination *ast.Node, unheard []*ast.Node, context *rule.Context) bool {
	return requestsources.EnclosingRequestHandler(pipe) != nil &&
		slices.ContainsFunc(unheard, func(stream *ast.Node) bool {
			return endsServerWhenItFails(stream, context) && (stream != destination || keepsDestination(pipe, context))
		}) &&
		!isDevelopmentServer(pipe, context)
}
