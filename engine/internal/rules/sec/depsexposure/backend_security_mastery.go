package depsexposure

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const expressMissingHelmetRuleID = "express-missing-helmet"

var headerMiddlewarePattern = jsre.MustCompile(
	`['"](?:helmet|@fastify\/helmet|fastify-helmet|koa-helmet|lusca|hono\/secure-headers)(?:\/[^'"]*)?['"]`, "")

// Headers set by hand count as handled; the usual pair that helmet exists to provide.
var manualHeaderPattern = jsre.MustCompile(`x-content-type-options|strict-transport-security`, "i")

var registeredTestSource = jsre.MustCompile(
	`(?:(?:^|\/)(?:__tests__|__fixtures__|__mocks__|e2e|playwright|cypress)\/)|(?:\.(?:test|spec|e2e|e2e-spec|itest|e2e-test)\.[cm]?[jt]sx?$)`, "")

const expressMissingHelmetContextualReason = "Reverse proxies and CDNs (Nginx, Cloudflare, ALB) often set security headers outside Node; dismiss if headers are handled at the edge."
const headerDefaults = "`Strict-Transport-Security`, `X-Content-Type-Options`, `X-Frame-Options` and other defaults"
const expressMessage = "This server app starts without `helmet` security headers middleware. Add `app.use(helmet())` to set " + headerDefaults + " (or set them at your reverse proxy)."
const fastifyMessage = "This Fastify server starts without security headers middleware. Register `@fastify/helmet` (`app.register(helmet)`) to set " + headerDefaults + " (or set them at your reverse proxy)."

var helmetMessages = map[requestsql.ServerFramework]string{
	requestsql.ServerFrameworkExpress:     expressMessage,
	requestsql.ServerFrameworkNest:        expressMessage,
	requestsql.ServerFrameworkNestFastify: fastifyMessage,
	requestsql.ServerFrameworkFastify:     fastifyMessage,
	requestsql.ServerFrameworkKoa:         "This Koa server starts without security headers middleware. Add `app.use(helmet())` from `koa-helmet` to set " + headerDefaults + " (or set them at your reverse proxy).",
	requestsql.ServerFrameworkHono:        "This Hono server starts without security headers middleware. Add `app.use(secureHeaders())` from `hono/secure-headers` to set " + headerDefaults + " (or set them at your reverse proxy).",
}

// Whether the argument, or the function it calls, is an import of something one of the sources declares.
func importsFromSources(argument *ast.Node, context *rule.Context, sources map[*ast.SourceFile]bool) bool {
	reference := argument
	if ast.IsCallExpression(argument) {
		reference = tsx.Unreparse(argument.Expression())
	}
	if !ast.IsIdentifier(reference) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(reference)
	if symbol == nil || symbol.Flags&ast.SymbolFlagsAlias == 0 {
		return false
	}
	target := context.Checker.GetAliasedSymbol(symbol)
	if target == nil {
		return false
	}
	for _, declaration := range target.Declarations {
		if sources[ast.GetSourceFileOfNode(declaration)] {
			return true
		}
	}
	return false
}

// Whether node is a `use` or `register` call on the server.
func registersOn(node *ast.Node, server *ast.Symbol, context *rule.Context) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := tsx.Unreparse(node.Expression())
	return ast.IsPropertyAccessExpression(callee) &&
		(callee.Name().Text() == "use" || callee.Name().Text() == "register") &&
		context.Checker.GetSymbolAtLocation(tsx.Unreparse(callee.Expression())) == server
}

// A server may register shared middleware exported by another workspace package.
func registeredHeaderMiddleware(call *ast.Node, context *rule.Context, sources map[*ast.SourceFile]bool) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(tsx.Unreparse(callee.Expression())) {
		return false
	}
	server := context.Checker.GetSymbolAtLocation(tsx.Unreparse(callee.Expression()))
	if server == nil {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if registersOn(node, server, context) {
			for _, argument := range tsx.Arguments(node) {
				if importsFromSources(argument, context, sources) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(context.File.AsNode())
}

// Header middleware or hand-set headers in a non-test source of the server's own package: another
// service of a monorepo, or a test that imports helmet, says nothing about this server.
func packageHandlesSecurityHeaders(call *ast.Node, context *rule.Context) bool {
	fileSystem := context.FS()
	serverPackage, serverPackageFound := secexposure.PackageRootOf(fileSystem, context.Program.TS, context.File.FileName())
	shared := map[*ast.SourceFile]bool{}
	for _, pattern := range []*jsre.Regexp{headerMiddlewarePattern, manualHeaderPattern} {
		for _, source := range secexposure.ProjectSourcesMatching(context.Program.TS, pattern) {
			if seccore.IsTestSource(fileSystem, context.Scan.CurrentDirectory, source.FileName()) {
				continue
			}
			// `packageRootOf(...) === serverPackage`: two files without a package.json share `undefined`.
			sourcePackage, sourcePackageFound := secexposure.PackageRootOf(fileSystem, context.Program.TS, source.FileName())
			if sourcePackageFound == serverPackageFound && sourcePackage == serverPackage {
				return true
			}
			shared[source] = true
		}
	}
	return len(shared) > 0 && registeredHeaderMiddleware(call, context, shared)
}

func BackendSecurityMasteryCheckCall(call *ast.Node, context *rule.Context) {
	framework := requestsql.StartedServerFramework(context.FS(), call, context.Checker)
	if framework == nil {
		return
	}
	file := ast.GetSourceFileOfNode(call).FileName()
	if seccore.CreateFileContext(context).IsTestSource() {
		return
	}
	scopedPath := sharedmisc.WorkspaceScopedPathOf(context, file, func(scanFile string) string {
		return requestnode.TestRelativePath(context.FS(), scanFile)
	})
	if registeredTestSource.Test(system.NormalizeSlashes(scopedPath)) {
		return
	}
	if packageHandlesSecurityHeaders(call, context) {
		return
	}
	context.Report(call, expressMissingHelmetRuleID, helmetMessages[*framework], expressMissingHelmetContextualReason, nil)
}
