// Port of lib/performance/request/request-heavy-work.ts.
// Express, NestJS, Fastify, Koa or Hono (on Node) server app without compression middleware registered in the project.
// CPU-heavy image (sharp) or PDF rendering inside an HTTP request handler.
package requestnode

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	requesthelpers "github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const compressionRule = "express-missing-compression"
const heavyMediaRule = "heavy-media-in-request-handler"

var compressionPattern = jsre.MustCompile(`['"](?:compression|shrink-ray-current|@fastify\/compress|koa-compress|hono\/compress)['"]`, "")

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
var compressionDependency = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

func programUsesCompression(context *rule.Context) bool {
	if context.Program == nil || context.Program.TS == nil {
		return false
	}
	return compressionByProgram.InProgram(context.Program, func() bool {
		for _, file := range context.Program.TS.SourceFiles() {
			// The native adapter has no getSourceFiles, so the TypeScript reads getToolingSourceFiles: the source
			// inputs outside node_modules.
			if !coresyntaxast.IsSourceInput(file.FileName()) || siblingDependencyPattern.Test(file.FileName()) {
				continue
			}
			if !file.IsDeclarationFile && !compressionDependency.Test(file.FileName()) && compressionPattern.Test(file.Text()) {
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

// `import sharp from 'sharp'` or `const sharp = require('sharp')` when sharp has no types; a
// project function that happens to be named sharp is not the library.
func boundToSharpModule(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if imported := tsx.FindAncestor(declaration, ast.IsImportDeclaration); imported != nil {
		specifier := imported.AsImportDeclaration().ModuleSpecifier
		return ast.IsStringLiteral(specifier) && specifier.Text() == "sharp"
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	call := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	arguments := tsx.Arguments(call)
	if !ast.IsIdentifier(callee) || callee.Text() != "require" || len(arguments) == 0 {
		return false
	}
	specifier := tsx.Unreparse(arguments[0])
	return ast.IsStringLiteral(specifier) && specifier.Text() == "sharp"
}

func isSharpCall(callee *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(callee) || callee.Text() != "sharp" {
		return false
	}
	return perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, sharpPackages) || boundToSharpModule(callee, context.Checker)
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
		for _, name := range candidate.packages {
			if requestsql.ImportsModule(source, name) {
				if declaredInPackageOrUntyped(callee, context, candidate.packages) {
					return candidate.kind
				}
				break
			}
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
