package reportcontext

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Patterns of lib/shared/analysis/execution-context.ts. `\s` never appears in them, so the RE2 spelling is the same.
var (
	testFilePattern            = regexp.MustCompile(`(?i)[.-](?:i?(?:spec|test)|int-spec|test-d)\.[cm]?[jt]sx?$`)
	testDirectoryPattern       = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint)/`)
	testFixturePattern         = regexp.MustCompile(`(?i)(?:^|/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)/`)
	testHelperDirectoryPattern = regexp.MustCompile(`(?i)(?:^|/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)/`)
	nestedFixtureDirectory     = regexp.MustCompile(`(?i)(?:^|/)(?:fixtures?|__fixtures__|__tests__|__mocks__)/`)
	qualityWorkspaceRole       = regexp.MustCompile(`(?i)(?:^|/)(quality/(?:testing|environments)(?:/.*)?)$`)
	testHelperFilePattern      = regexp.MustCompile(`(?i)(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$`)
	e2eFilePattern             = regexp.MustCompile(`(?i)[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)\.[cm]?[jt]sx?$`)
	e2eDirectoryPattern        = regexp.MustCompile(`(?i)(?:^|/)(?:e2e|cypress|playwright)/`)

	cliToolingPathPattern = regexp.MustCompile(`(?i)(?:^|/)(?:tools?|scripts?|codemods?|release-notes[^/]*|bundler|startup)/|(?:^|/)(?:src|cli)/commands?/`)
	createPackagePattern  = regexp.MustCompile(`(?i)^(?:packages/(?:@[^/]+/)?)?create-[\w-]+/`)
	browserPathPattern    = regexp.MustCompile(`(?i)(?:^|/)(?:client-only|frontend|components|hooks|composables|views|apps/(?:admin|dashboard)[^/]*)/`)
	serverRoutePattern    = regexp.MustCompile(`(?i)(?:^|/)(?:app/.*/route|pages/api/.*)\.[cm]?[jt]s$`)
	vendoredMinified      = regexp.MustCompile(`(?i)(?:(?:^|/)vendor/)|(?:[.-]min\.[cm]?js$)`)
	jsxFilePattern        = regexp.MustCompile(`(?i)\.[jt]sx$`)
	nodeShebangPattern    = regexp.MustCompile(`\bnode\b`)
)

var uiFrameworkImports = map[string]bool{
	"react": true, "react-dom": true, "preact": true, "vue": true, "svelte": true, "solid-js": true,
	"@angular/core": true, "next/navigation": true, "next/router": true, "client-only": true,
}

var serverImports = map[string]bool{
	"express": true, "fastify": true, "koa": true, "hono": true, "pg": true, "prisma": true, "@prisma/client": true,
	"typeorm": true, "drizzle-orm": true, "mongoose": true, "ioredis": true, "redis": true, "bullmq": true,
}

// Runtime names of ExecutionRuntime.
const (
	runtimeNodeServer  = "node-server"
	runtimeBrowser     = "browser"
	runtimeCLITooling  = "cli-tooling"
	runtimeTestFixture = "test-fixture"
	runtimeUnknown     = "unknown"
)

// testPathKind is testPathKind of execution-context.ts: the kind of test a path relative to its project names, or "".
func testPathKind(file string) string {
	normalized := normalizeSlashes(file)
	name := baseName(normalized)
	switch {
	case testFixturePattern.MatchString(normalized):
		return "fixture"
	case testHelperDirectoryPattern.MatchString(normalized) || testHelperFilePattern.MatchString(name):
		return "helper"
	case e2eFilePattern.MatchString(name) || e2eDirectoryPattern.MatchString(normalized):
		return "e2e"
	case testFilePattern.MatchString(name):
		return "test-file"
	case testDirectoryPattern.MatchString(normalized):
		return "test-directory"
	}
	return ""
}

// isVendoredMinified is isVendoredMinified of execution-context.ts.
func isVendoredMinified(fileName string) bool {
	return vendoredMinified.MatchString(normalizeSlashes(fileName))
}

// isPackageBinEntry is isPackageBinEntry of execution-context.ts.
func isPackageBinEntry(fileName string, profile *packageProfile) bool {
	if profile == nil || !profile.hasBin {
		return false
	}
	resolved := resolvePath("", fileName)
	if profile.bins[resolved] {
		return true
	}
	// Compiled .js bin entries correspond to .ts sources in the same location.
	if strings.HasSuffix(strings.ToLower(resolved), ".ts") {
		return profile.bins[resolved[:len(resolved)-3]+".js"]
	}
	return false
}

// importSpecifiers is importSpecifiers of execution-context.ts: the modules of the value imports.
func importSpecifiers(file *ast.SourceFile) []string {
	var specifiers []string
	for _, statement := range file.Statements.Nodes {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ImportClause != nil && declaration.ImportClause.IsTypeOnly() {
			continue
		}
		if declaration.ModuleSpecifier.Kind == ast.KindStringLiteral {
			specifiers = append(specifiers, declaration.ModuleSpecifier.Text())
		}
	}
	return specifiers
}

// hasUseClientDirective is hasUseClientDirective of execution-context.ts.
func hasUseClientDirective(file *ast.SourceFile) bool {
	for _, statement := range file.Statements.Nodes {
		if statement.Kind != ast.KindExpressionStatement || statement.Expression().Kind != ast.KindStringLiteral {
			return false
		}
		if statement.Expression().Text() == "use client" {
			return true
		}
	}
	return false
}

// firstLine is `text.split(/\r?\n/, 1)[0]`.
func firstLine(text string) string {
	end := strings.IndexByte(text, '\n')
	if end < 0 {
		return text
	}
	return strings.TrimSuffix(text[:end], "\r")
}

// classifyTestOrCli is classifyTestOrCli of execution-context.ts; "" is undefined.
func classifyTestOrCli(file *ast.SourceFile, relative string, scope workspaceFileScope, profile *packageProfile) string {
	if scope.testKind != "" {
		return runtimeTestFixture
	}
	text := file.Text()
	if strings.HasPrefix(text, "#!") && nodeShebangPattern.MatchString(firstLine(text)) {
		return runtimeCLITooling
	}
	if isPackageBinEntry(file.FileName(), profile) {
		return runtimeCLITooling
	}
	if profile != nil && profile.hasBin && !profile.hasServerDeps {
		return runtimeCLITooling
	}
	if cliToolingPathPattern.MatchString(relative) || cliToolingPathPattern.MatchString(scope.scopedPath) ||
		createPackagePattern.MatchString(scope.scopedPath) {
		return runtimeCLITooling
	}
	return ""
}

// classifyBrowserOrServer is classifyBrowserOrServer of execution-context.ts for a call without a program, which is how
// review-context.ts asks: the DOM-only tsconfig test needs compiler options and is skipped there too.
func classifyBrowserOrServer(file *ast.SourceFile, relative string, scoped string, profile *packageProfile) string {
	imports := importSpecifiers(file)
	if serverRoutePattern.MatchString(relative) || serverRoutePattern.MatchString(scoped) {
		return runtimeNodeServer
	}
	browser := jsxFilePattern.MatchString(normalizeSlashes(file.FileName())) || hasUseClientDirective(file)
	for _, specifier := range imports {
		browser = browser || uiFrameworkImports[specifier]
	}
	browser = browser || browserPathPattern.MatchString(relative) || browserPathPattern.MatchString(scoped)
	browser = browser || (profile != nil && profile.hasUIDeps && !profile.hasServerDeps && !profile.hasBin)
	if browser {
		return runtimeBrowser
	}
	for _, specifier := range imports {
		if strings.HasPrefix(specifier, "node:") || serverImports[specifier] || strings.HasPrefix(specifier, "@nestjs/") {
			return runtimeNodeServer
		}
	}
	return runtimeUnknown
}

var executionRuntimeKey = rule.NewKey[string]("reportcontext.execution-runtime")

// executionRuntime is classifyExecutionContext(sourceFile).runtime of execution-context.ts.
func executionRuntime(context *rule.Context) string {
	return executionRuntimeKey.InFile(context, func() string {
		files := projectFilesOf(context)
		fileName := context.FileName()
		var profile *packageProfile
		if root, found := files.findPackageRoot(parentDirectory(resolvePath("", fileName))); found {
			profile = files.packageProfileForRoot(root)
		}
		scope := files.workspaceScopeForFile(fileName)
		relative := files.relativePathInProject(fileName)
		if runtime := classifyTestOrCli(context.File, relative, scope, profile); runtime != "" {
			return runtime
		}
		return classifyBrowserOrServer(context.File, relative, scope.scopedPath, profile)
	})
}
