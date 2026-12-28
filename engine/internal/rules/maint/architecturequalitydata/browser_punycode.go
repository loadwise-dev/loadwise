package architecturequalitydata

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const bundledPunycodeReason = "This browser extension declares the userland punycode package and is bundled, so the bare import resolves to that package."

var (
	bundlerPackages = []string{"esbuild", "webpack", "vite", "rollup", "parcel", "browserify", "@rspack/core", "@rsbuild/core", "wxt"}
	// A web page can also be rendered on a server, where the built-in would load. A browser extension cannot.
	extensionPackages = []string{"webextension-polyfill", "@types/chrome", "@types/webextension-polyfill", "@types/firefox-webext-browser"}
)

// bundledIntoExtension proves that a bare `punycode` import never reaches Node: Node itself loads its built-in even
// when the package of that name is installed, so the dependency alone says nothing.
func bundledIntoExtension(files vfs.FS, source *ast.SourceFile, filename string) bool {
	root, found := frontendlifecycle.NearestPackageRoot(files, tspath.GetDirectoryPath(filename))
	if !found {
		return false
	}
	dependencies := frontendlifecycle.ManifestDependencies(files, root)
	if !dependencies.Has("punycode") || !hasAny(dependencies, bundlerPackages) || !hasAny(dependencies, extensionPackages) {
		return false
	}
	switch sharedmisc.ClassifyExecutionContext(files, source, nil).Runtime {
	case sharedmisc.RuntimeCLITooling, sharedmisc.RuntimeTestFixture, sharedmisc.RuntimeNodeServer:
		return false
	}
	return !usesOtherBuiltin(source)
}

func hasAny(dependencies *jskit.Set[string], names []string) bool {
	return slices.ContainsFunc(names, dependencies.Has)
}

// usesOtherBuiltin is true for a file that needs Node for something else, or names the built-in module itself.
func usesOtherBuiltin(source *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		module, ok := runtimeModuleName(node, true)
		if ok && module != "punycode" && (strings.HasPrefix(module, "node:") || analysis.IsNodeBuiltin(module)) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}
