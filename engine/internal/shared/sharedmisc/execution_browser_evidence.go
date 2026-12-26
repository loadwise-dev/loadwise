package sharedmisc

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A folder called tools or scripts, or a package that also ships a command, only suggests developer tooling. What a file
// itself does in a page outweighs that, unless the same file also uses something only a server-side process has.

var (
	componentScriptPattern = jsre.MustCompile(`\.(?:vue|svelte)(?:\.loadwise-script)?\.[cm]?[jt]sx?$`, "i")
	webRootPattern         = jsre.MustCompile(`(?:^|\/)(?:htdocs|public_html|wwwroot|webroot)\/`, "i")
	packageSourcePattern   = jsre.MustCompile(`^src\/`, "i")
	// These draw into a page. React alone does not: command-line programs use it with their own renderer.
	pageRendererPackage = jsre.MustCompile(`^(?:react-dom|vue|svelte|preact|solid-js|@angular\/core)$`, "")
)

var pageRendererImports = jskit.NewSet(
	"react-dom", "react-dom/client", "vue", "svelte", "preact", "solid-js", "@angular/core",
	"next/router", "client-only",
)

var pageGlobals = jskit.NewSet("window", "document", "customElements")

// Modules that exist only outside a page, or that hand a script a page of its own.
var processModules = jskit.NewSet(
	"fs", "fs/promises", "child_process", "os", "readline", "net", "http", "https", "worker_threads", "cluster", "module",
	"fs-extra", "commander", "yargs", "execa", "shelljs",
	"react-dom/server", "vue/server-renderer", "@vue/server-renderer", "svelte/server", "preact-render-to-string", "ink", "puppeteer", "puppeteer-core", "playwright", "playwright-core", "@playwright/test",
	"selenium-webdriver", "webdriverio", "jsdom", "jsdom-global", "global-jsdom", "happy-dom", "linkedom", "cheerio",
)

var processMembers = jskit.NewSet("argv", "exit", "exitCode", "stdout", "stderr", "stdin", "cwd", "chdir")

var processGlobals = jskit.NewSet("__dirname", "__filename", "Deno", "Bun")

// A script that drives a browser hands these a function, sometimes by name, that runs in the page it opened. So nothing
// in its file shows where the file itself runs.
var remotePageCalls = jskit.NewSet(
	"evaluate", "evaluateHandle", "evaluateOnNewDocument", "evaluateAll", "$eval", "$$eval", "addInitScript",
	"waitForFunction", "executeScript", "executeAsyncScript",
)

func isProcessModule(specifier string) bool {
	return strings.HasPrefix(specifier, "node:") || processModules.Has(specifier)
}

func isServerModule(specifier string) bool {
	return specifier == "server-only" || serverImports.Has(specifier) || strings.HasPrefix(specifier, "@nestjs/")
}

var hookName = jsre.MustCompile(`^use[A-Z]`, "")

// importsHook: server code of a Next.js project imports `cache` of react and `redirect` of next/navigation too, but only
// code of the page can run their hooks.
func importsHook(sourceFile *ast.SourceFile, module string) bool {
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		if !ast.IsImportDeclaration(statement) || statement.AsImportDeclaration().ModuleSpecifier.Text() != module {
			return false
		}
		clause := statement.AsImportDeclaration().ImportClause
		if clause == nil || clause.AsImportClause().NamedBindings == nil || !ast.IsNamedImports(clause.AsImportClause().NamedBindings) {
			return false
		}
		return slices.ContainsFunc(clause.AsImportClause().NamedBindings.Elements(), func(imported *ast.Node) bool {
			return hookName.Test(imported.PropertyNameOrName().Text())
		})
	})
}

func importsPageRenderer(sourceFile *ast.SourceFile, specifier string, profile *packageProfile) bool {
	switch specifier {
	case "next/navigation":
		return importsHook(sourceFile, specifier)
	case "react":
		return profile != nil && profile.hasPageRenderer && (!profile.hasNext || importsHook(sourceFile, specifier))
	}
	return pageRendererImports.Has(specifier)
}

type browserEvidence struct {
	// reason says what proves that the file runs in a page, or "".
	reason string
	// usesProcess: the file uses something that exists only outside a page.
	usesProcess bool
}

// readGlobals walks the file once.
func readGlobals(sourceFile *ast.SourceFile) (usesProcess, usesPage bool) {
	var pageReferences []*ast.Node
	alsoRunsElsewhere := false
	declaredScopes := map[string][]*ast.Node{}
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) {
			return
		}
		usesProcess = usesProcess || namesProcess(node)
		if !pageGlobals.Has(node.Text()) {
			return
		}
		usesProcess = usesProcess || installsPageGlobal(node)
		alsoRunsElsewhere = alsoRunsElsewhere || ast.IsTypeOfExpression(tsx.Parent(OutermostExpression(node)))
		if ast.IsDeclaration(tsx.Parent(node)) && tsx.Parent(node).Name() == node {
			declaredScopes[node.Text()] = append(declaredScopes[node.Text()], declarationScope(tsx.Parent(node)))
		} else if isUsedValue(node) {
			pageReferences = append(pageReferences, node)
		}
	})
	// A module that asks whether there is a page at all expects to run without one too.
	usesPage = !alsoRunsElsewhere && slices.ContainsFunc(pageReferences, func(reference *ast.Node) bool {
		return !isDeclaredAround(reference, declaredScopes[reference.Text()])
	})
	return usesProcess, usesPage
}

// installsPageGlobal: `global.window = dom.window` gives a script outside a page something that looks like one.
func installsPageGlobal(name *ast.Node) bool {
	member := tsx.Parent(name)
	return ast.IsPropertyAccessExpression(member) && member.Name() == name && ast.IsAssignmentTarget(member) &&
		ast.IsIdentifier(member.Expression()) && (member.Expression().Text() == "global" || member.Expression().Text() == "globalThis")
}

func namesProcess(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	switch {
	case processGlobals.Has(identifier.Text()):
		return !ast.IsPropertyAccessExpression(parent) || parent.Name() != identifier
	case remotePageCalls.Has(identifier.Text()):
		// `document.evaluate` runs an XPath query in the page itself.
		return ast.IsPropertyAccessExpression(parent) && parent.Name() == identifier && ast.IsCallExpression(tsx.Parent(parent)) &&
			tsx.Text(ast.GetSourceFileOfNode(parent), parent.Expression()) != "document"
	case identifier.Text() == "process":
		return ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == identifier &&
			processMembers.Has(parent.Name().Text())
	case identifier.Text() == "require":
		if !ast.IsCallExpression(parent) || tsx.Unreparse(parent.Expression()) != identifier || len(tsx.Arguments(parent)) == 0 {
			return false
		}
		module := tsx.Arguments(parent)[0]
		return ast.IsStringLiteralLike(module) && isProcessModule(module.Text())
	}
	return false
}

// isUsedValue: `document.title` or `$(document)`. A bare name can be a property, a type or only an existence test.
func isUsedValue(identifier *ast.Node) bool {
	holder := tsx.Parent(OutermostExpression(identifier))
	if ast.IsPropertyAccessExpression(holder) || ast.IsElementAccessExpression(holder) {
		return tsx.Unreparse(holder.Expression()) == OutermostExpression(identifier)
	}
	return ast.IsCallExpression(holder)
}

// declarationScope is the function, or the file, that a declaration of a page global's name covers.
func declarationScope(declaration *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(declaration), func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
}

// isDeclaredAround: the name belongs to the file, not to the page.
func isDeclaredAround(reference *ast.Node, scopes []*ast.Node) bool {
	return tsx.FindAncestor(reference, func(node *ast.Node) bool { return slices.Contains(scopes, node) }) != nil
}

// onlyDeclares: a module that does nothing when it loads is not a script somebody runs.
func onlyDeclares(sourceFile *ast.SourceFile) bool {
	exports := false
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExpressionStatement(statement) || ast.IsIterationStatement(statement, false) || ast.IsTryStatement(statement) ||
			ast.IsIfStatement(statement) || ast.IsBlock(statement) {
			return false
		}
		exports = exports || ast.IsExportDeclaration(statement) || ast.IsExportAssignment(statement) ||
			ast.GetCombinedModifierFlags(statement)&ast.ModifierFlagsExport != 0
	}
	return exports
}

func (files *executionFiles) browserEvidenceOf(sourceFile *ast.SourceFile, relative string, profile *packageProfile) browserEvidence {
	if known, ok := files.browserEvidence[sourceFile]; ok {
		return known
	}
	evidence := findBrowserEvidence(sourceFile, relative, profile)
	files.browserEvidence[sourceFile] = evidence
	return evidence
}

func findBrowserEvidence(sourceFile *ast.SourceFile, relative string, profile *packageProfile) browserEvidence {
	rendersPages := profile != nil && profile.hasPageRenderer
	if hasDirective(sourceFile, "use server") || serverRoutePattern.Test(relative) {
		return browserEvidence{usesProcess: true}
	}
	importsRenderer := false
	for _, specifier := range importSpecifiers(sourceFile) {
		if isProcessModule(specifier) || isServerModule(specifier) {
			return browserEvidence{usesProcess: true}
		}
		importsRenderer = importsRenderer || importsPageRenderer(sourceFile, specifier, profile)
	}
	usesProcess, usesPage := readGlobals(sourceFile)
	switch {
	case usesProcess:
		return browserEvidence{usesProcess: true}
	case usesPage:
		return browserEvidence{reason: "page globals"}
	case importsRenderer || componentScriptPattern.Test(sourceFile.FileName()) || HasUseClientDirective(sourceFile):
		return browserEvidence{reason: "page renderer import"}
	case webRootPattern.Test(relative):
		return browserEvidence{reason: "web root path"}
	case rendersPages && !profile.hasServerDeps && !profile.hasBin && packageSourcePattern.Test(relative) && onlyDeclares(sourceFile):
		return browserEvidence{reason: "source module of a page-rendering package"}
	}
	return browserEvidence{}
}

// RunsInPage reports whether the file's own code proves that it runs in a browser page, whatever its folder is called.
func RunsInPage(context *rule.Context, sourceFile *ast.SourceFile) bool {
	files := executionFilesOf(context)
	var profile *packageProfile
	if root, found := files.findPackageRoot(parentDirectory(files.resolve(sourceFile.FileName()))); found {
		profile = files.packageProfileForRoot(root)
	}
	return files.browserEvidenceOf(sourceFile, files.relativePathInProject(sourceFile.FileName()), profile).reason != ""
}
