package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Which Node server framework a call starts: `app.listen()` on an Express, NestJS, Fastify or Koa
// app, or `serve()` from @hono/node-server. Shared by express-missing-helmet and
// express-missing-compression, which both report the server start when the project registers no
// middleware for it.

// ServerFramework is the TS `ServerFramework` union.
type ServerFramework string

const (
	ServerFrameworkExpress     ServerFramework = "express"
	ServerFrameworkNest        ServerFramework = "nest"
	ServerFrameworkNestFastify ServerFramework = "nest-fastify"
	ServerFrameworkFastify     ServerFramework = "fastify"
	ServerFrameworkKoa         ServerFramework = "koa"
	ServerFrameworkHono        ServerFramework = "hono"
)

var (
	expressPackages = []string{"express", "@types/express", "@types/express-serve-static-core"}
	nestPackages    = []string{"@nestjs/common", "@nestjs/core"}
	fastifyPackages = []string{"fastify"}
	koaPackages     = []string{"koa", "@types/koa"}
)

// moduleImportPatterns is the module-level pattern map of the TS: a pure function of the module name. The TS
// moduleImportCache (per source file) is only a speed-up of a pure test, and keying a process-wide table by source
// file would keep every program's files alive, so ImportsModule tests the text each time.
var (
	moduleImportPatterns rule.Memo[string, *jsre.Regexp]
	regexpSpecialChars   = jsre.MustCompile(`[.*+?^${}()|[\]\\]`, "g")
)

// moduleMention is a module that a file may import.
type moduleMention struct {
	file   *ast.SourceFile
	module string
}

var moduleMentionsKey = rule.NewKey[map[moduleMention]bool]("requestsql.module-mentions")

// MayImport is ImportsModule for a check that asks about every call of a file: the text is searched once per module.
func MayImport(sourceFile *ast.SourceFile, moduleName string, typeChecker *checker.Checker) bool {
	mentions := moduleMentionsKey.InChecker(typeChecker, func() map[moduleMention]bool { return map[moduleMention]bool{} })
	key := moduleMention{sourceFile, moduleName}
	mentioned, known := mentions[key]
	if !known {
		mentioned = ImportsModule(sourceFile, moduleName)
		mentions[key] = mentioned
	}
	return mentioned
}

// ImportsModule ports importsModule.
func ImportsModule(sourceFile *ast.SourceFile, moduleName string) bool {
	pattern := moduleImportPatterns.Get(moduleName, func() *jsre.Regexp {
		escaped := regexpSpecialChars.Replace(moduleName, func(match *jsre.Match) string { return "\\" + match.Groups[0] })
		return jsre.MustCompile(`['"]`+escaped+`(?:/[^'"]*)?['"]`, "")
	})
	return pattern.Test(sourceFile.Text())
}

// appInitializer: the call or `new` expression a `const app = ...` receiver is initialized with, past `await`. Nil
// when undefined.
func appInitializer(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	value := callsyntax.SkipOuterExpressions(declaration.Initializer())
	for ast.IsAwaitExpression(value) {
		value = callsyntax.SkipOuterExpressions(value.Expression())
	}
	if ast.IsCallExpression(value) || ast.IsNewExpression(value) {
		return value
	}
	return nil
}

// initializedByExpressCall: `const app = express()` when express has no types: the receiver itself must be the app, so
// `io.listen()` or a second server in the same file is not mistaken for it.
func initializedByExpressCall(receiver *ast.Node, typeChecker *checker.Checker) bool {
	call := appInitializer(receiver, typeChecker)
	return call != nil && ast.IsCallExpression(call) && ast.IsIdentifier(call.Expression()) &&
		call.Expression().Text() == "express"
}

// nestFactoryMethod: the `NestFactory` method a `const app = await NestFactory.create(AppModule)` receiver comes from.
func nestFactoryMethod(receiver *ast.Node, typeChecker *checker.Checker) (string, bool) {
	call := appInitializer(receiver, typeChecker)
	if call == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return "", false
	}
	callee := call.Expression()
	if ast.IsIdentifier(callee.Expression()) && callee.Expression().Text() == "NestFactory" {
		return callee.Name().Text(), true
	}
	return "", false
}

// isNestHttpListen: only `NestFactory.create()` serves HTTP; a `createMicroservice()` app listens on a transport such
// as Redis or gRPC and sends no HTTP responses.
func isNestHttpListen(fileSystem vfs.FS, callee *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if method, ok := nestFactoryMethod(receiver, typeChecker); ok {
		return method == "create"
	}
	return perfanalysis.DeclaredInPackage(fileSystem, callee, typeChecker, nestPackages)
}

func isRequireOf(expression *ast.Node, moduleName string) bool {
	call := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != "require" {
		return false
	}
	arguments := tsx.Arguments(call)
	return len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == moduleName
}

// initializedByPackageFactory: `Fastify()`, `new Koa()` or `require('fastify')({ logger: true })` with the factory
// bound to the package, so a project function that shares the name is not mistaken for it.
func initializedByPackageFactory(receiver *ast.Node, typeChecker *checker.Checker, moduleName string) bool {
	initializer := appInitializer(receiver, typeChecker)
	if initializer == nil {
		return false
	}
	factory := initializer.Expression()
	if factory == nil {
		return false
	}
	if isRequireOf(factory, moduleName) {
		return true
	}
	if !ast.IsIdentifier(factory) {
		return false
	}
	binding := securitybindings.ImportedFrom(factory, typeChecker)
	return binding != nil && binding.Module == moduleName
}

func listenedFramework(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *ServerFramework {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "listen" {
		return nil
	}
	sourceFile := ast.GetSourceFileOfNode(call)
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	framework := func(value ServerFramework) *ServerFramework { return &value }
	if MayImport(sourceFile, "express", typeChecker) &&
		(perfanalysis.DeclaredInPackage(fileSystem, callee, typeChecker, expressPackages) || initializedByExpressCall(receiver, typeChecker)) {
		return framework(ServerFrameworkExpress)
	}
	if MayImport(sourceFile, "@nestjs/core", typeChecker) && isNestHttpListen(fileSystem, callee, receiver, typeChecker) {
		if MayImport(sourceFile, "@nestjs/platform-fastify", typeChecker) {
			return framework(ServerFrameworkNestFastify)
		}
		return framework(ServerFrameworkNest)
	}
	if MayImport(sourceFile, "fastify", typeChecker) &&
		(perfanalysis.DeclaredInPackage(fileSystem, callee, typeChecker, fastifyPackages) || initializedByPackageFactory(receiver, typeChecker, "fastify")) {
		return framework(ServerFrameworkFastify)
	}
	if MayImport(sourceFile, "koa", typeChecker) &&
		(perfanalysis.DeclaredInPackage(fileSystem, callee, typeChecker, koaPackages) || initializedByPackageFactory(receiver, typeChecker, "koa")) {
		return framework(ServerFrameworkKoa)
	}
	return nil
}

// isHonoNodeServe: Hono on Node starts through `serve()`; on Workers, Bun and Deno the runtime serves the app, which
// has no start call to report.
func isHonoNodeServe(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if !ast.IsIdentifier(callee) {
		return false
	}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	return binding != nil && binding.Module == "@hono/node-server" && binding.Exported != nil && *binding.Exported == "serve"
}

// StartedServerFramework returns nil when undefined. It takes a leading fileSystem (playbook section 5): the TS
// declaredInPackage reads the project model when a declaration is unresolved.
func StartedServerFramework(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *ServerFramework {
	if isHonoNodeServe(call, typeChecker) {
		framework := ServerFrameworkHono
		return &framework
	}
	return listenedFramework(fileSystem, call, typeChecker)
}
