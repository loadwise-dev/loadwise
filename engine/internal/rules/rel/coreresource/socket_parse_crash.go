package coreresource

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A host with a dot after ws:// or wss:// is another party's server, not this machine.
	remoteSocketURL   = jsre.MustCompile(`^wss?://(?:[a-z0-9-]+\.)+[a-z]{2,}(?::[0-9]+)?(?:[/?#]|$)`, "i")
	standInSocketPath = jsre.MustCompile(`(?:^|[/._-])[a-z]*(?:mock|stub|fake)s?(?:[/._-]|$)`, "i")
	messageRegistrars = map[string]bool{"on": true, "once": true, "addListener": true, "addEventListener": true}
	survivesCrashes   = rule.NewKey[bool](unitID + ".survivesCrashes")
)

// socketParseCrash proves that malformed text from another party ends the process: a synchronous `message` listener of
// a Node socket parses it with nothing to catch the throw. It is nil when any part of that is not shown.
func socketParseCrash(parse *ast.Node, context *rule.Context) *rule.Object {
	arguments := tsx.Arguments(parse)
	if len(arguments) == 0 || context.Program == nil || context.Checker == nil {
		return nil
	}
	listener := tsx.FindAncestor(parse, ast.IsFunctionLike)
	if listener == nil || (!ast.IsArrowFunction(listener) && !ast.IsFunctionExpression(listener)) || isAsync(listener) {
		return nil
	}
	receiver := messageReceiver(listener)
	if receiver == nil || isInsideTry(parse) || !isMessageText(arguments[0], listener, context) {
		return nil
	}
	fileName := context.FileName()
	if requestnode.IsTestSource(context.FS(), fileName) ||
		standInSocketPath.Test(sharedmisc.WorkspaceScopedPath(context.FS(), fileName, nil)) {
		return nil
	}
	if !isClientOfServer(receiver, context) && !isRemoteSocket(receiver, context) {
		return nil
	}
	if projectSurvivesCrashes(context) {
		return nil
	}
	return rule.NewObject().
		Set("confidence", "confirmed").
		Set("confidenceReason", ruleproof.SocketParseCrash)
}

// messageReceiver is `socket` of `socket.on('message', listener)` or `socket.onmessage = listener`; nil otherwise.
func messageReceiver(listener *ast.Node) *ast.Node {
	value := sharedmisc.OutermostExpression(listener)
	parent := tsx.Parent(value)
	if ast.IsBinaryExpression(parent) {
		assignment := parent.AsBinaryExpression()
		target := sharedmisc.UnwrapExpression(assignment.Left)
		if assignment.OperatorToken.Kind == ast.KindEqualsToken && assignment.Right == value &&
			ast.IsPropertyAccessExpression(target) && target.Name().Text() == "onmessage" {
			return target.Expression()
		}
		return nil
	}
	receiver, event := listenedEvent(parent, value)
	if event != "message" {
		return nil
	}
	return receiver
}

// listenedEvent splits `receiver.on("event", listener)`.
func listenedEvent(call, listener *ast.Node) (receiver *ast.Node, event string) {
	if call == nil || !ast.IsCallExpression(call) || len(tsx.Arguments(call)) < 2 || tsx.Arguments(call)[1] != listener {
		return nil, ""
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	name := tsx.Arguments(call)[0]
	if !ast.IsPropertyAccessExpression(callee) || !messageRegistrars[callee.Name().Text()] || !ast.IsStringLiteralLike(name) {
		return nil, ""
	}
	return callee.Expression(), name.Text()
}

// isMessageText follows `String(event.data)`, `data.toString()` and `message.data` back to the listener's argument.
func isMessageText(text, listener *ast.Node, context *rule.Context) bool {
	parameters := tsx.Parameters(listener)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	message := context.Checker.GetSymbolAtLocation(parameters[0].Name())
	value := sharedmisc.UnwrapExpression(text)
	for {
		switch {
		case ast.IsPropertyAccessExpression(value) && value.Name().Text() == "data":
			value = sharedmisc.UnwrapExpression(value.Expression())
		case ast.IsCallExpression(value) && len(tsx.Arguments(value)) == 1 && ast.IsIdentifier(value.Expression()) &&
			value.Expression().Text() == "String":
			value = sharedmisc.UnwrapExpression(tsx.Arguments(value)[0])
		case ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(value.Expression()) &&
			value.Expression().Name().Text() == "toString":
			value = sharedmisc.UnwrapExpression(value.Expression().Expression())
		default:
			return ast.IsIdentifier(value) && message != nil && context.Checker.GetSymbolAtLocation(value) == message
		}
	}
}

// importedModule is the module an identifier, or the root of `WebSocket.Server`, is imported from; "" otherwise.
func importedModule(expression *ast.Node, context *rule.Context) string {
	for ast.IsPropertyAccessExpression(expression) {
		expression = expression.Expression()
	}
	if !ast.IsIdentifier(expression) {
		return ""
	}
	symbol := context.Checker.GetSymbolAtLocation(expression)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return ""
	}
	for current := symbol.Declarations[0]; current != nil; current = tsx.Parent(current) {
		if ast.IsImportDeclaration(current) {
			return current.AsImportDeclaration().ModuleSpecifier.Text()
		}
	}
	return ""
}

// isNodeSocket is `new WebSocket(url)` of the `ws` package, or of Node's own global in a file that imports a Node
// module, which a browser bundle cannot.
func isNodeSocket(creation *ast.Node, context *rule.Context) bool {
	if !ast.IsNewExpression(creation) {
		return false
	}
	constructor := sharedmisc.UnwrapExpression(creation.Expression())
	if importedModule(constructor, context) == "ws" {
		return true
	}
	if !ast.IsIdentifier(constructor) || constructor.Text() != "WebSocket" {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(constructor)
	if symbol != nil && len(symbol.Declarations) > 0 && !ast.GetSourceFileOfNode(symbol.Declarations[0]).IsDeclarationFile {
		return false
	}
	for _, statement := range context.File.Statements.Nodes {
		if ast.IsImportDeclaration(statement) && strings.HasPrefix(statement.AsImportDeclaration().ModuleSpecifier.Text(), "node:") {
			return true
		}
	}
	return false
}

// isClientOfServer is the socket a `ws` server hands to its `connection` listener, so any client writes its messages.
func isClientOfServer(receiver *ast.Node, context *rule.Context) bool {
	receiver = sharedmisc.UnwrapExpression(receiver)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return false
	}
	handler := tsx.Parent(symbol.ValueDeclaration)
	if len(tsx.Parameters(handler)) == 0 || tsx.Parameters(handler)[0] != symbol.ValueDeclaration {
		return false
	}
	server, event := listenedEvent(tsx.Parent(sharedmisc.OutermostExpression(handler)), sharedmisc.OutermostExpression(handler))
	if event != "connection" || !ast.IsIdentifier(server) {
		return false
	}
	creation := sharedmisc.ConstInitializer(server, context.Checker)
	if creation == nil {
		return false
	}
	creation = sharedmisc.UnwrapExpression(creation)
	return ast.IsNewExpression(creation) && importedModule(sharedmisc.UnwrapExpression(creation.Expression()), context) == "ws"
}

// socketHolder is the name a new socket is kept under: `const socket = …`, `{ ws: … }` or `this.ws = …`.
func socketHolder(creation *ast.Node) string {
	value := sharedmisc.OutermostExpression(creation)
	parent := tsx.Parent(value)
	switch {
	case ast.IsVariableDeclaration(parent), ast.IsPropertyAssignment(parent), ast.IsPropertyDeclaration(parent):
		if name := parent.Name(); name != nil && ast.IsIdentifier(name) {
			return name.Text()
		}
	case ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == value:
		target := parent.AsBinaryExpression().Left
		if ast.IsPropertyAccessExpression(target) {
			return target.Name().Text()
		}
		if ast.IsIdentifier(target) {
			return target.Text()
		}
	}
	return ""
}

// fileSockets are the client sockets a file creates: the names they are kept under, and whether every one connects to a
// literal address of another host.
type fileSockets struct {
	holders   map[string]bool
	allRemote bool
}

var fileSocketsKey = rule.NewKey[fileSockets](unitID + ".fileSockets")

func socketsOf(context *rule.Context) fileSockets {
	return fileSocketsKey.InFile(context, func() fileSockets {
		sockets := fileSockets{holders: map[string]bool{}, allRemote: true}
		tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
			if isNodeSocket(node, context) {
				sockets.holders[socketHolder(node)] = true
				sockets.allRemote = sockets.allRemote && connectsRemotely(node, context)
			}
		})
		return sockets
	})
}

// isRemoteSocket is a client socket in a file whose every socket connects to a literal address of another host.
func isRemoteSocket(receiver *ast.Node, context *rule.Context) bool {
	receiver = sharedmisc.UnwrapExpression(receiver)
	name := ""
	if ast.IsIdentifier(receiver) {
		name = receiver.Text()
	} else if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name().Text()
	}
	sockets := socketsOf(context)
	return name != "" && sockets.holders[name] && sockets.allRemote
}

func connectsRemotely(creation *ast.Node, context *rule.Context) bool {
	arguments := tsx.Arguments(creation)
	if len(arguments) == 0 {
		return false
	}
	address := sharedmisc.UnwrapExpression(arguments[0])
	if ast.IsIdentifier(address) {
		if initializer := sharedmisc.ConstInitializer(address, context.Checker); initializer != nil {
			address = sharedmisc.UnwrapExpression(initializer)
		}
	}
	return ast.IsStringLiteralLike(address) && remoteSocketURL.Test(address.Text())
}

// projectSurvivesCrashes is true when the project names `uncaughtException` anywhere: such a handler may keep the
// process running, so ending it is no longer what Node does.
func projectSurvivesCrashes(context *rule.Context) bool {
	if context.Program.TS == nil {
		return true
	}
	return survivesCrashes.InProgram(context.Program, func() bool {
		for _, file := range context.Program.TS.GetSourceFiles() {
			if !file.IsDeclarationFile && strings.Contains(file.Text(), "uncaughtException") &&
				!requestnode.IsTestSource(context.FS(), file.FileName()) {
				return true
			}
		}
		return false
	})
}
