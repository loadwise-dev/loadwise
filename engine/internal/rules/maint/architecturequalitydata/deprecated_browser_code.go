package architecturequalitydata

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const bundledModuleReason = "This code is bundled for a browser or a mobile app, where the bare import resolves to the installed package of that name and not to Node's deprecated module."

var (
	frontendBundlers = []string{"webpack", "webpack-cli", "vite", "esbuild", "rollup", "parcel", "browserify", "react-scripts", "@rsbuild/core", "@rspack/core"}
	webpackBundlers  = []string{"webpack", "webpack-cli", "@rspack/core", "react-scripts"}
	// A desktop renderer can require Node's own module, so a bundler proves nothing there.
	desktopRuntimePackages = []string{"electron", "nw"}
	// Modules that only a browser bundle has a use for.
	browserOnlyModules = []string{"jquery", "react-dom", "react-dom/client"}
	nodeFolders        = []string{"scripts", "tools", "bin", "server"}
	// Folders of a mobile project that hold its server or its serverless functions.
	backendFolders = []string{"api", "functions", "backend", "netlify", "cli"}
	serverPackages = []string{"express", "koa", "fastify", "hono", "next", "ws", "@nestjs/core", "@hapi/hapi", "firebase-functions", "@vercel/node"}
	// A page function handed to one of these reads `window`, while the file itself runs in Node.
	browserDrivers = []string{"puppeteer", "puppeteer-core", "playwright", "playwright-core", "@playwright/test", "webdriverio", "selenium-webdriver", "testcafe", "jsdom"}
	browserObjects = []string{"window", "document", "location"}
	requestObjects = []string{"req", "request"}
)

// contextualizeBrowserModules keeps `url` and `punycode` findings out of the default list where a bundler decides what
// those names mean. It reads manifests, so it runs after the file's own findings are loaded.
func contextualizeBrowserModules(files vfs.FS, source *ast.SourceFile, findings []*rule.Finding) {
	for _, module := range []struct{ name, message string }{{"url", urlParseMessage}, {"punycode", punycodeMessage}} {
		reports := func(finding *rule.Finding) bool {
			return finding.RuleID() == "deprecated-node-api" && finding.String("message") == module.message && finding.String("contextualReason") == ""
		}
		if !slices.ContainsFunc(findings, reports) || !resolvesInBundle(files, source, module.name) {
			continue
		}
		for index, finding := range findings {
			if reports(finding) {
				// The finding can come from the cache, so the manifest's answer goes on a copy.
				contextual := *finding
				contextual.Object = *finding.Object.Clone()
				findings[index] = contextual.Set("contextualReason", bundledModuleReason)
			}
		}
	}
}

func resolvesInBundle(files vfs.FS, source *ast.SourceFile, module string) bool {
	imported := runtimeModules(source)
	usesNodeOnly := func(name string) bool {
		return name != "url" && name != "punycode" && analysis.IsNodeBuiltin(name)
	}
	if !imported.Has(module) || slices.ContainsFunc(imported.Values(), usesNodeOnly) {
		return false
	}
	filename := system.NormalizeSlashes(source.FileName())
	// A bundler never loads the package's own scripts or its unit tests: Node runs them.
	if liesInFolder(files, filename, nodeFolders) || slices.ContainsFunc(browserDrivers, imported.Has) || servesRequests(source) ||
		sharedmisc.TestPathKindInProject(files, source.FileName(), nil) != sharedmisc.TestPathNone {
		return false
	}
	declared := inheritedDependencies(files, filename)
	if slices.ContainsFunc(desktopRuntimePackages, declared.Has) {
		return false
	}
	// Without an installed package of that name the bundler's shim is the same old API.
	if !declared.Has(module) {
		return false
	}
	browserSign := slices.ContainsFunc(browserOnlyModules, imported.Has) || readsBrowserObject(source)
	// Node has a punycode of its own, so only an installed package and a bundler that prefers it say otherwise. Vite
	// also renders on the server, where the narrower checks of punycode_import.go apply.
	if module == "punycode" {
		return browserSign && slices.ContainsFunc(webpackBundlers, declared.Has)
	}
	// Metro has no Node modules, so an installed package is what a React Native import means.
	if isMobilePackage(files, filename) {
		return true
	}
	return browserSign && slices.ContainsFunc(frontendBundlers, declared.Has)
}

// isMobilePackage is a file of a React Native package that holds no server. A manifest further up says nothing: the
// root of a workspace can list what only its mobile package uses.
func isMobilePackage(files vfs.FS, filename string) bool {
	root, found := frontendlifecycle.NearestPackageRoot(files, tspath.GetDirectoryPath(filename))
	if !found || liesInFolder(files, filename, backendFolders) {
		return false
	}
	own := frontendlifecycle.ManifestDependencies(files, root)
	return own.Has("react-native") && !slices.ContainsFunc(serverPackages, own.Has)
}

func liesInFolder(files vfs.FS, filename string, names []string) bool {
	root, found := frontendlifecycle.NearestPackageRoot(files, tspath.GetDirectoryPath(filename))
	if !found {
		return false
	}
	folders := strings.Split(strings.TrimPrefix(filename, root+"/"), "/")
	return slices.ContainsFunc(folders[:len(folders)-1], func(folder string) bool {
		return slices.Contains(names, folder)
	})
}

func runtimeModules(source *ast.SourceFile) *jskit.Set[string] {
	modules := jskit.NewSet[string]()
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if module, found := runtimeModuleName(node, true); found {
			modules.Add(module)
		}
	})
	return modules
}

// inheritedDependencies joins the manifests of the file's package and of every folder above it.
func inheritedDependencies(files vfs.FS, filename string) *jskit.Set[string] {
	declared := jskit.NewSet[string]()
	folder := tspath.GetDirectoryPath(filename)
	for {
		root, found := frontendlifecycle.NearestPackageRoot(files, folder)
		if !found {
			return declared
		}
		for _, name := range frontendlifecycle.ManifestDependencies(files, root).Values() {
			declared.Add(name)
		}
		folder = tspath.GetDirectoryPath(root)
		if folder == root {
			return declared
		}
	}
}

// servesRequests is a file that also runs on a server: it reads a request, or asks whether there is a window.
func servesRequests(source *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		asksForWindow := ast.IsTypeOfExpression(node) && ast.IsIdentifier(node.Expression()) && slices.Contains(browserObjects, node.Expression().Text())
		readsRequest := ast.IsPropertyAccessExpression(node) &&
			(node.Name().Text() == "req" || ast.IsIdentifier(node.Expression()) && slices.Contains(requestObjects, node.Expression().Text()))
		if asksForWindow || readsRequest {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// readsBrowserObject is `window.x`, `document.x` or `location.x` where the file declares no such name itself.
func readsBrowserObject(source *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsPropertyAccessExpression(node) && ast.IsIdentifier(node.Expression()) {
			name := node.Expression().Text()
			if slices.Contains(browserObjects, name) && !declaresName(source, name, nil) {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}
