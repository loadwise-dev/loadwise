package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	programReason    = "This program does its work and ends, and nothing can import it, so its output is for whoever runs it."
	diagnosticReason = "This message is printed only when a debug, verbose or development switch turns it on."
)

var (
	promptModules = jskit.NewSet("inquirer", "@inquirer/prompts", "@clack/prompts", "prompts", "enquirer", "readline", "node:readline", "readline/promises", "node:readline/promises", "commander", "yargs", "minimist", "arg", "cac", "meow", "ora")
	// Calls that leave a result for the operator: files written and commands run.
	operatorCalls = jskit.NewSet("parseArgs", "writeFile", "writeFileSync", "appendFile", "appendFileSync", "outputFile", "outputJson", "writeJson", "copyFile", "copyFileSync", "cpSync", "rmSync", "execSync", "execFile", "execFileSync", "spawnSync", "execa", "execaSync")
	// Short names that patterns, queries and other objects have too.
	ambiguousCalls  = jskit.NewSet("exec", "cp", "rm")
	operatorObjects = jskit.NewSet("fs", "fsp", "fsPromises", "promises", "child_process", "childProcess", "shell", "sh")
	// Calls that keep a process alive: then its console is a service's log.
	servingCalls = jskit.NewSet("listen", "serve", "createServer", "express", "fastify", "Fastify", "Hono", "Koa", "Elysia", "Server", "WebSocketServer", "setInterval", "schedule", "scheduleJob", "CronJob", "Worker", "Queue", "subscribe", "consume", "whenReady", "addEventListener", "create", "startServer", "spawn", "fork")
	// Calls that answer requests or events with the function they are given.
	handlerCalls = jskit.NewSet("get", "post", "put", "patch", "delete", "use", "all", "on", "route")
)

func calledName(call *ast.Node) string {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

// worksForOperator is whether a call writes a file or runs a command.
func worksForOperator(call *ast.Node) bool {
	name := calledName(call)
	if !ambiguousCalls.Has(name) {
		return operatorCalls.Has(name)
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsIdentifier(callee) || ast.IsIdentifier(callee.Expression()) && operatorObjects.Has(callee.Expression().Text())
}

// loopsForever is `while (true)` or `for (;;)`, the main loop of a worker.
func loopsForever(node *ast.Node) bool {
	return ast.IsWhileStatement(node) && tsx.Unreparse(node.Expression()).Kind == ast.KindTrueKeyword ||
		ast.IsForStatement(node) && node.AsForStatement().Condition == nil
}

// isOperatorProgram is a module without exports that asks for input, writes files or runs commands, and that starts
// nothing that keeps running.
func isOperatorProgram(sourceFile *ast.SourceFile) bool {
	if exportsSomething(sourceFile) || strings.Contains(sourceFile.Text(), "module.exports") {
		return false
	}
	servesOperator := slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) && promptModules.Has(statement.ModuleSpecifier().Text())
	})
	keepsRunning := maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if loopsForever(node) {
			return model.WalkStepStop
		}
		if !ast.IsCallExpression(node) && !ast.IsNewExpression(node) {
			return model.WalkStepContinue
		}
		name := calledName(node)
		if servingCalls.Has(name) || handlerCalls.Has(name) && slices.ContainsFunc(tsx.Arguments(node), ast.IsFunctionLike) {
			return model.WalkStepStop
		}
		servesOperator = servesOperator || worksForOperator(node)
		return model.WalkStepContinue
	})
	return servesOperator && !keepsRunning
}

var (
	diagnosticWords = jskit.NewSet("debug", "debugging", "verbose")
	devWords        = jskit.NewSet("dev", "development")
	quietWords      = jskit.NewSet("silent", "quiet")
	switchWords     = jskit.NewSet("is", "in", "enable", "enabled", "should", "use", "log", "logs", "logging", "show", "print", "mode", "env", "environment", "build", "flag", "node", "app")
)

// diagnosticSwitch is whether a condition is a switch for diagnostics by its name, such as isDev, this.debug or
// options.verbose. inverted is a switch that turns output off, such as silent.
func diagnosticSwitch(condition *ast.Node) (isSwitch bool, inverted bool) {
	condition = unwrapParentheses(condition)
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		isSwitch, inverted = diagnosticSwitch(tsx.Unreparse(condition.AsPrefixUnaryExpression().Operand))
		return isSwitch, !inverted
	}
	if ast.IsCallExpression(condition) && len(tsx.Arguments(condition)) == 0 {
		condition = tsx.Unreparse(condition.Expression())
	}
	name := ""
	if ast.IsIdentifier(condition) {
		if name = condition.Text(); isSetToTrue(condition) {
			return false, false
		}
	} else if ast.IsPropertyAccessExpression(condition) {
		name = condition.Name().Text()
	}
	words := nameWords(name)
	if slices.ContainsFunc(words, diagnosticWords.Has) {
		return true, false
	}
	namesOnly := func(marker *jskit.Set[string]) bool {
		return slices.ContainsFunc(words, marker.Has) &&
			!slices.ContainsFunc(words, func(word string) bool { return !marker.Has(word) && !switchWords.Has(word) })
	}
	return namesOnly(devWords) || namesOnly(quietWords), namesOnly(quietWords)
}

// isSetToTrue is whether the file itself turns the switch on, as in `const debug = true`.
func isSetToTrue(name *ast.Node) bool {
	return maintanalysis.SearchNodes(ast.GetSourceFileOfNode(name).AsNode(), func(node *ast.Node) model.WalkStep {
		var target, value *ast.Node
		if ast.IsVariableDeclaration(node) {
			target, value = node.Name(), node.Initializer()
		} else if ast.IsAssignmentExpression(node, true) {
			target, value = node.AsBinaryExpression().Left, node.AsBinaryExpression().Right
		}
		if value != nil && value.Kind == ast.KindTrueKeyword && ast.IsIdentifier(target) && target.Text() == name.Text() {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// turnsOnDiagnostics is whether a condition holds only when a switch for diagnostics is on, or off for a false one.
func turnsOnDiagnostics(condition *ast.Node, holds bool) bool {
	condition = unwrapParentheses(condition)
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		joined := ast.KindAmpersandAmpersandToken
		if !holds {
			joined = ast.KindBarBarToken
		}
		return binary.OperatorToken.Kind == joined &&
			(turnsOnDiagnostics(tsx.Unreparse(binary.Left), holds) || turnsOnDiagnostics(tsx.Unreparse(binary.Right), holds))
	}
	isSwitch, inverted := diagnosticSwitch(condition)
	return isSwitch && inverted != holds
}

// isSwitchedDiagnostic is whether a console call runs only behind such a switch: around it, or in a return before it.
func isSwitchedDiagnostic(node *ast.Node) bool {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		switch {
		case ast.IsIfStatement(parent) && child != tsx.Unreparse(parent.Expression()):
			if turnsOnDiagnostics(tsx.Unreparse(parent.Expression()), child == parent.AsIfStatement().ThenStatement) {
				return true
			}
		case ast.IsBinaryExpression(parent) && child == parent.AsBinaryExpression().Right &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
			if turnsOnDiagnostics(tsx.Unreparse(parent.AsBinaryExpression().Left), true) {
				return true
			}
		case ast.IsBlock(parent):
			if leavesWithoutDiagnostics(parent, child) {
				return true
			}
		}
	}
	return false
}

// leavesWithoutDiagnostics: `if (!debug) return;` before the statement.
func leavesWithoutDiagnostics(block, before *ast.Node) bool {
	for _, statement := range tsx.Statements(block) {
		if statement == before {
			return false
		}
		if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
			continue
		}
		then := statement.AsIfStatement().ThenStatement
		if ast.IsBlock(then) && len(tsx.Statements(then)) == 1 {
			then = tsx.Statements(then)[0]
		}
		if ast.IsReturnStatement(then) && turnsOnDiagnostics(tsx.Unreparse(statement.Expression()), false) {
			return true
		}
	}
	return false
}

var (
	servingMessage = jsre.MustCompile(`\b(?:listening|running|started|serving)\b[^.!?]*\b(?:on|at)\b|\b(?:server|app|api|service|worker|site|ui|docs|dashboard|playground|graphql)\b[^.!?]*\b(?:ready|available|live)\b[^.!?]*\b(?:on|at)\b|\bon :?$`, "i")
	failureMessage = jsre.MustCompile(`\b(?:fail(?:ed|ure)?|errors?|not|cannot|unable)\b`, "i")
	addressWords   = jskit.NewSet("port", "host", "hostname", "address", "url", "origin")
)

// announcesAddress is a message that a server is up and where: it says so and prints a port, host or address. One that
// reads a request is about that request.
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
	return printsAddress && !readsRequest && servingMessage.Test(message) && !failureMessage.Test(whole)
}
