package quality

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const serverNoun = `\b(?:server|app|application|api|backend|gateway|proxy|service|worker|site|ui|docs|dashboard|playground|graphql|websocket)\b`

var (
	// An order can be started and a file can be ready too, so those words need a server beside them. `on :` before a
	// port needs none.
	servingMessage = jsre.MustCompile(`\b(?:listening|serving)\b[^.!?]*\b(?:on|at)\b|`+
		serverNoun+`[^.!?]*\b(?:running|started|ready|available|live)\b[^.!?]*\b(?:on|at)\b|`+
		`\b(?:running|started)\b[^.!?]*`+serverNoun+`[^.!?]*\b(?:on|at)\b|\bon :$`, "i")
	failureMessage = jsre.MustCompile(`\b(?:fail(?:ed|ure)?|errors?|not|cannot|unable)\b`, "i")
	addressWords   = jskit.NewSet("port", "host", "hostname", "address", "url", "origin")

	startupVerbs = jskit.NewSet("start", "bootstrap", "boot", "main", "init", "run", "launch", "listen", "listening", "serve", "setup")
	startupNouns = jskit.NewSet("server", "servers", "app", "application", "api", "backend", "gateway", "proxy", "service", "worker", "http", "https", "express", "apollo", "standalone", "web", "dev", "on")
	listenCalls  = jskit.NewSet("listen", "serve")
)

// announcesAddress is a message that a server is up and where: code that starts it says so and prints a port, host or
// address. One that reads a request is about that request.
func announcesAddress(node *ast.Node) bool {
	message, whole, printsAddress, readsRequest := "", "", false, false
	for _, argument := range tsx.Arguments(node) {
		maintanalysis.WalkNodes(argument, func(part *ast.Node) {
			switch {
			case ast.IsStringLiteralLike(part) || ast.IsTemplateHead(part) || ast.IsTemplateMiddle(part) || ast.IsTemplateTail(part):
				whole += part.Text()
				if !printsAddress {
					message += part.Text()
				}
			case ast.IsIdentifier(part):
				readsRequest = readsRequest || part.Text() == "req" || part.Text() == "request"
				words := nameWords(part.Text())
				printsAddress = printsAddress || len(words) > 0 && addressWords.Has(words[len(words)-1])
			}
		})
	}
	return printsAddress && !readsRequest && servingMessage.Test(message) && !failureMessage.Test(whole) && runsAtStartup(node)
}

// runsAtStartup is true for module-level code, a function that starts a server by its name or its calls, and a
// callback of such a function: `startServer().then(() => ...)`.
func runsAtStartup(node *ast.Node) bool {
	owner := tsx.FindAncestor(node, ast.IsFunctionLike)
	if owner == nil || isStartupName(loggerCandidateName(owner)) || isStartupName(loggerCandidateName(tsx.Parent(owner))) || callsListen(owner) {
		return true
	}
	caller := tsx.Parent(owner)
	for ast.IsParenthesizedExpression(caller) {
		caller = tsx.Parent(caller)
	}
	if !ast.IsCallExpression(caller) {
		return false
	}
	if unwrapParentheses(tsx.Unreparse(caller.Expression())) == owner {
		return runsAtStartup(caller)
	}
	return chainStartsServer(caller)
}

// isStartupName is whether a name says that it starts a server and nothing else, so startServer but not startOrder.
func isStartupName(name string) bool {
	words := nameWords(name)
	return slices.ContainsFunc(words, startupVerbs.Has) &&
		!slices.ContainsFunc(words, func(word string) bool { return !startupVerbs.Has(word) && !startupNouns.Has(word) })
}

func callsListen(function *ast.Node) bool {
	return maintanalysis.SearchNodes(function, func(node *ast.Node) model.WalkStep {
		if ast.IsCallExpression(node) && listenCalls.Has(calledName(node)) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// chainStartsServer looks for the starting call in `server.listen(options).then(callback)`.
func chainStartsServer(call *ast.Node) bool {
	for link := call; ast.IsCallExpression(link) || ast.IsPropertyAccessExpression(link); link = tsx.Unreparse(link.Expression()) {
		if ast.IsCallExpression(link) && isStartupName(calledName(link)) {
			return true
		}
	}
	return false
}
