// Express, NestJS, Fastify, Koa or Hono (on Node) server app without compression middleware registered in the project.
// CPU-heavy image (sharp) or PDF rendering inside an HTTP request handler.
package requestnode

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	requesthelpers "github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const compressionRule = "express-missing-compression"
const heavyMediaRule = "heavy-media-in-request-handler"

var compressionPackages = map[string]bool{
	"compression": true, "shrink-ray-current": true, "@fastify/compress": true,
	"koa-compress": true, "hono/compress": true,
}

const payloadSaving = "to reduce JSON and HTML payload sizes"
const expressCompression = "This Express server has no response compression middleware (`compression`). Enable `app.use(compression())` (or handle gzip/brotli at your reverse proxy) " + payloadSaving + "."
const fastifyCompression = "This Fastify server has no response compression plugin. Register `@fastify/compress` (or handle gzip/brotli at your reverse proxy) " + payloadSaving + "."

var compressionMessages = map[requestsql.ServerFramework]string{
	"express":      expressCompression,
	"nest":         "This NestJS server has no response compression middleware (`compression`). Enable `app.use(compression())` (or handle gzip/brotli at your reverse proxy) " + payloadSaving + ".",
	"nest-fastify": fastifyCompression,
	"fastify":      fastifyCompression,
	"koa":          "This Koa server has no response compression middleware. Enable `app.use(compress())` from `koa-compress` (or handle gzip/brotli at your reverse proxy) " + payloadSaving + ".",
	"hono":         "This Hono server has no response compression middleware. Enable `app.use(compress())` from `hono/compress` (or handle gzip/brotli at your reverse proxy) " + payloadSaving + ".",
}
var sharpPackages = []string{"sharp"}

// Only calls that do the rendering: pdf-lib's PDFDocument.create() builds an empty document cheaply.
var pdfRenderers = []struct {
	packages     []string
	method, kind string
}{
	{[]string{"puppeteer", "puppeteer-core"}, "pdf", "headless browser PDF rendering"},
	{[]string{"html-pdf"}, "create", "html-pdf rendering"},
}

const compressionReason = "Reverse proxies (Nginx, Cloudflare, ALB) often compress responses outside Node; dismiss if compression is handled at the edge."
const heavyMediaReason = "Offloading changes the API: a client that needs the rendered file in the same response, or a low-traffic internal endpoint, may keep the work in the handler."

var compressionByProgram = rule.NewKey[bool](unitID + ".compression")

func runtimeCompressionImport(statement *ast.Node) bool {
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return true
	}
	if clause.IsTypeOnly() {
		return false
	}
	bindings := clause.AsImportClause().NamedBindings
	if clause.Name() != nil || bindings == nil || ast.IsNamespaceImport(bindings) {
		return true
	}
	for _, element := range bindings.Elements() {
		if !element.IsTypeOnly() {
			return true
		}
	}
	return len(bindings.Elements()) == 0
}

func compressionSource(file *ast.SourceFile, typeChecker *checker.Checker) bool {
	text := file.Text()
	// Every accepted package except shrink-ray-current contains the literal "compress".
	if !strings.Contains(text, "compress") && !strings.Contains(text, "shrink-ray-current") {
		return false
	}
	if !isProjectSourceCandidate(file) {
		return false
	}
	return requestsql.ContainsMatchingNode(file.AsNode(), func(node *ast.Node) bool {
		if !ast.IsStringLiteralLike(node) || !compressionPackages[node.Text()] {
			return false
		}
		specifier := sharedmisc.OutermostExpression(node)
		parent := tsx.Parent(specifier)
		switch parent.Kind {
		case ast.KindImportDeclaration:
			return parent.AsImportDeclaration().ModuleSpecifier == node && runtimeCompressionImport(parent)
		case ast.KindExternalModuleReference:
			declaration := tsx.Parent(parent)
			return ast.IsImportEqualsDeclaration(declaration) && !declaration.IsTypeOnly()
		case ast.KindCallExpression:
			args := tsx.Arguments(parent)
			if len(args) == 0 || tsx.Unreparse(args[0]) != specifier {
				return false
			}
			callee := sharedmisc.UnwrapExpression(parent.Expression())
			return callee.Kind == ast.KindImportKeyword ||
				(len(args) == 1 && coresyntaxast.IsUnshadowedGlobal(callee, "require", typeChecker))
		}
		return false
	}, false)
}

func programUsesCompression(context *rule.Context) bool {
	if context.Program == nil || context.Program.TS == nil {
		return false
	}
	return compressionByProgram.InProgram(context.Program, func() bool {
		for _, file := range context.Program.TS.SourceFiles() {
			if compressionSource(file, context.Checker) {
				return true
			}
		}
		return false
	})
}

func isServerStart(call *ast.Node, context *rule.Context) *requestsql.ServerFramework {
	fileSystem := context.FS()
	if sharedmisc.TestPathKindInProjectOf(context, ast.GetSourceFileOfNode(call).FileName(), func(file string) string { return requesthelpers.TestRelativePath(fileSystem, file) }) != "" {
		return nil
	}
	return requestsql.StartedServerFramework(fileSystem, call, context.Checker)
}

// With or without package types, only the default export or CommonJS factory can render images.
func boundToSharpModule(identifier *ast.Node, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ResolveImportedBinding(identifier, typeChecker, nil)
	if binding == nil || binding.Module != "sharp" || binding.Exported == nil {
		return false
	}
	return *binding.Exported == "default" || *binding.Exported == "*"
}

var fileMayUseSharp = rule.NewKey[bool](unitID + ".fileMayUseSharp")

func isSharpCall(callee *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(callee) {
		return false
	}
	if callee.Text() != "sharp" && !fileMayUseSharp.InFile(context, func() bool { return strings.Contains(context.File.Text(), "sharp") }) {
		return false
	}
	return boundToSharpModule(callee, context.Checker) ||
		(callee.Text() == "sharp" && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, sharpPackages))
}

func importsAnyModule(source *ast.SourceFile, names []string, typeChecker *checker.Checker) bool {
	for _, name := range names {
		if requestsql.MayImport(source, name, typeChecker) {
			return true
		}
	}
	return false
}

func pdfRenderKind(callee *ast.Node, context *rule.Context) string {
	if !ast.IsPropertyAccessExpression(callee) {
		return ""
	}
	source := ast.GetSourceFileOfNode(callee)
	for _, candidate := range pdfRenderers {
		if candidate.method != callee.Name().Text() {
			continue
		}
		if importsAnyModule(source, candidate.packages, context.Checker) && declaredInPackageOrUntyped(callee, context, candidate.packages) {
			return candidate.kind
		}
	}
	return ""
}

// Without the package's types the method has no declaration; the import above is then the only evidence.
func declaredInPackageOrUntyped(callee *ast.Node, context *rule.Context, packages []string) bool {
	symbol := context.Checker.GetSymbolAtLocation(callee.Name())
	return symbol == nil || len(symbol.Declarations) == 0 || perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, packages)
}

func heavyMediaKind(call *ast.Node, context *rule.Context) string {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if isSharpCall(callee, context) {
		return "sharp image processing"
	}
	return pdfRenderKind(callee, context)
}

func Check(context *rule.Context, call *ast.Node) {
	if framework := isServerStart(call, context); framework != nil {
		if !programUsesCompression(context) {
			context.Report(call, compressionRule, compressionMessages[*framework], compressionReason, nil)
		}
		return
	}
	if requestsources.EnclosingRequestHandler(call) == nil {
		return
	}
	mediaKind := heavyMediaKind(call, context)
	if mediaKind == "" {
		return
	}
	context.Report(call, heavyMediaRule, "Running "+mediaKind+" directly inside an HTTP request handler consumes CPU/memory on the request path and risks request timeouts under load. Offload it to a background job queue (e.g. BullMQ) or a dedicated worker thread.", heavyMediaReason, nil)
}

func init() {
	rule.Register(rule.Entry{Hook: perf.HookCall, Name: "request/request-heavy-work#check", Unit: unitID, Rules: []string{compressionRule, heavyMediaRule}, Node: Check})
}
