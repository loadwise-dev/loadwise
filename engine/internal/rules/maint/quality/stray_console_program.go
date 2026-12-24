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

const programReason = "This program does its work and ends, and nothing can import it, so its output is for whoever runs it."

var (
	promptModules = jskit.NewSet("inquirer", "@inquirer/prompts", "@clack/prompts", "prompts", "enquirer", "readline", "node:readline", "readline/promises", "node:readline/promises", "commander", "yargs", "minimist", "arg", "cac", "meow", "ora")
	// Calls that leave a result for the operator: files written and commands run.
	operatorCalls = jskit.NewSet("parseArgs", "writeFile", "writeFileSync", "appendFile", "appendFileSync", "outputFile", "outputJson", "writeJson", "copyFile", "copyFileSync", "cpSync", "rmSync", "execSync", "execFile", "execFileSync", "spawnSync", "execa", "execaSync")
	// Short names that patterns, queries and other objects have too.
	ambiguousCalls  = jskit.NewSet("exec", "cp", "rm")
	operatorObjects = jskit.NewSet("fs", "fsp", "fsPromises", "promises", "child_process", "childProcess", "shell", "sh")
	// Calls that keep a process alive: then its console is a service's log.
	servingCalls = jskit.NewSet("listen", "serve", "createServer", "express", "fastify", "Fastify", "Hono", "Koa", "Elysia", "Server", "WebSocketServer", "setInterval", "schedule", "scheduleJob", "CronJob", "Worker", "Queue", "subscribe", "consume", "whenReady", "addEventListener", "create", "startServer", "spawn", "fork")
	// A script calls other servers with these, and one that starts its own has a serving call.
	httpModules = jskit.NewSet("http", "node:http", "http2", "node:http2")
	// Calls that answer requests or events with the function they are given.
	handlerCalls = jskit.NewSet("get", "post", "put", "patch", "delete", "use", "all", "on", "route")
	// Methods that bring up a server or a bot: `await bot.launch()`.
	launchMethods = jskit.NewSet("launch", "login", "start", "bootstrap")
	servingWords  = jskit.NewSet("server", "app", "bootstrap", "listen")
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
	if exportsSomething(sourceFile) || strings.Contains(sourceFile.Text(), "module.exports") ||
		importsPackage(sourceFile, isServerFramework) || startsService(sourceFile) {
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

func isServerFramework(module string) bool {
	return isServicePackage(module) && !httpModules.Has(module)
}

// startsService is whether a file starts something that stays up but is defined elsewhere: `await bot.launch()`, or
// `await boot()` with startServer imported as boot.
func startsService(sourceFile *ast.SourceFile) bool {
	starters := importedServerStarters(sourceFile)
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if !ast.IsCallExpression(node) || !isRunForEffect(node) {
			return model.WalkStepContinue
		}
		callee := tsx.Unreparse(node.Expression())
		if ast.IsIdentifier(callee) && starters.Has(callee.Text()) ||
			ast.IsPropertyAccessExpression(callee) && launchMethods.Has(callee.Name().Text()) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// isRunForEffect is whether nothing keeps the result of a call. A script keeps what it starts, to stop it later:
// `const browser = await chromium.launch()`.
func isRunForEffect(call *ast.Node) bool {
	child, parent := call, tsx.Parent(call)
	for ast.IsAwaitExpression(parent) || ast.IsVoidExpression(parent) || ast.IsPropertyAccessExpression(parent) ||
		ast.IsCallExpression(parent) && parent.Expression() == child {
		child, parent = parent, tsx.Parent(parent)
	}
	return ast.IsExpressionStatement(parent)
}

// importedServerStarters holds the local names of functions from the project's own modules that bring up a server,
// judged by the original name or by the module.
func importedServerStarters(sourceFile *ast.SourceFile) *jskit.Set[string] {
	starters := jskit.NewSet[string]()
	for _, binding := range moduleBindings(sourceFile) {
		if isOwnModule(binding.module) && (namesServerStart(binding.original) || isServerModule(binding.module)) {
			starters.Add(binding.local)
		}
	}
	return starters
}

type moduleBinding struct{ module, original, local string }

// moduleBindings lists the names a file imports or requires.
func moduleBindings(sourceFile *ast.SourceFile) []moduleBinding {
	bindings := []moduleBinding{}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) && statement.ImportClause() != nil {
			module, clause := statement.ModuleSpecifier().Text(), statement.ImportClause()
			bindings = append(bindings, namesTakenFrom(module, clause.Name())...)
			bindings = append(bindings, namesTakenFrom(module, clause.AsImportClause().NamedBindings)...)
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if module := requiredPackage(declaration.Initializer()); module != "" {
				bindings = append(bindings, namesTakenFrom(module, declaration.Name())...)
			}
		}
	}
	return bindings
}

// namesTakenFrom reads `name`, `{ original as local }` or `{ original: local }`.
func namesTakenFrom(module string, names *ast.Node) []moduleBinding {
	if names == nil {
		return nil
	}
	if ast.IsIdentifier(names) {
		return []moduleBinding{{module, names.Text(), names.Text()}}
	}
	if !ast.IsNamedImports(names) && !ast.IsObjectBindingPattern(names) {
		return nil
	}
	bindings := []moduleBinding{}
	for _, element := range names.Elements() {
		if ast.IsIdentifier(element.Name()) {
			bindings = append(bindings, moduleBinding{module, element.PropertyNameOrName().Text(), element.Name().Text()})
		}
	}
	return bindings
}

func isOwnModule(module string) bool {
	return startsWithAny(module, []string{".", "@/", "~/", "#"})
}

// namesServerStart accepts startServer and bootstrap, but not main or run: a script has those too.
func namesServerStart(name string) bool {
	return isStartupName(name) && slices.ContainsFunc(nameWords(name), servingWords.Has)
}

// isServerModule is `./server`, `./http-server.js` or `./server/index.js`, but not `./server/seed`, and not a
// test's `./echo-server`.
func isServerModule(module string) bool {
	segments := strings.Split(module, "/")
	last := len(segments) - 1
	name := fileExtension.Replace(segments[last], func(*jsre.Match) string { return "" })
	if name == "index" && last > 0 {
		name = segments[last-1]
	}
	words := nameWords(name)
	return slices.Contains(words, "server") && !slices.ContainsFunc(words, func(word string) bool { return !startupNouns.Has(word) })
}
