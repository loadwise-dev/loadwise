package quality

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	electronBuilderConfigName  = jsre.MustCompile(`^electron-builder\.[cm]?[jt]s$`, "")
	electronBuilderConfigNames = []string{
		"package.json", "electron-builder.yml", "electron-builder.yaml", "electron-builder.json", "electron-builder.json5",
		"electron-builder.toml", "electron-builder.js", "electron-builder.cjs", "electron-builder.mjs", "electron-builder.ts",
	}
	// The hooks that electron-builder documents, with the module that a configuration gives for one.
	electronBuilderHook = regexp.MustCompile(`(?m)(?:^|[\s{,"'])(?:before(?:Build|Pack)|after(?:Extract|Pack|Sign|AllArtifactBuild)|` +
		`artifactBuild(?:Started|Completed)|msiProjectCreated|appxManifestCreated|onNodeModuleFile)["']?\s*[:=]\s*(?:require\(\s*)?["']?([\w@./-]+)`)
	scriptExtension = regexp.MustCompile(`\.[cm]?[jt]s$`)
)

// isElectronBuilderConfig recognises the file electron-builder loads by default. The tool looks for it beside the
// package manifest only, so a module of the same name deeper in the sources is ordinary code.
func isElectronBuilderConfig(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	file := sourceFile.FileName()
	return electronBuilderConfigName.Test(tspath.GetBaseFileName(file)) &&
		fileSystem.FileExists(tspath.CombinePaths(tspath.GetDirectoryPath(file), "package.json"))
}

// isElectronBuilderHook recognises a module that the electron-builder configuration of its package runs while it packages
// the application. The configuration names the compiled copy of a TypeScript module, which lies under an output folder.
func isElectronBuilderHook(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	file := sourceFile.FileName()
	root, found := nearest(fileSystem, tspath.GetDirectoryPath(file), func(folder string) (string, bool) {
		return folder, fileSystem.FileExists(tspath.CombinePaths(folder, "package.json"))
	})
	if !found {
		return false
	}
	manifest, _ := fileSystem.ReadFile(tspath.CombinePaths(root, "package.json"))
	if !strings.Contains(manifest, "electron-builder") {
		return false
	}
	module := withoutScriptExtension(rule.RelativePosix(root, file))
	return slices.ContainsFunc(electronBuilderConfigNames, func(name string) bool {
		text, _ := fileSystem.ReadFile(tspath.CombinePaths(root, name))
		return slices.ContainsFunc(electronBuilderHook.FindAllStringSubmatch(text, -1), func(hook []string) bool {
			return strings.HasSuffix("/"+withoutScriptExtension(path.Clean(hook[1])), "/"+module)
		})
	})
}

func withoutScriptExtension(file string) string {
	return scriptExtension.ReplaceAllString(file, "")
}

// isElectronPackagedCheck recognises `app.isPackaged` of Electron, which is false only when a developer runs the app
// from its sources.
func isElectronPackagedCheck(hoisted hoistedBindingCache, expression *ast.Node, sourceFile *ast.SourceFile) bool {
	if !ast.IsPropertyAccessExpression(expression) || expression.Name().Text() != "isPackaged" {
		return false
	}
	app := tsx.Unreparse(expression.Expression())
	return ast.IsIdentifier(app) && app.Text() == "app" && !hasLocalBinding(hoisted, app, "app", sourceFile.AsNode()) &&
		(namedConsoleImport(sourceFile, "electron", "app", "app") || requiresElectronApp(sourceFile))
}

// requiresElectronApp finds `const { app } = require('electron')` at the top of the file.
func requiresElectronApp(sourceFile *ast.SourceFile) bool {
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsVariableStatement(statement) &&
			slices.ContainsFunc(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, bindsRequiredElectronApp)
	})
}

func bindsRequiredElectronApp(declaration *ast.Node) bool {
	if !ast.IsObjectBindingPattern(declaration.Name()) || declaration.Initializer() == nil {
		return false
	}
	call := tsx.Unreparse(declaration.Initializer())
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != "require" {
		return false
	}
	arguments := tsx.Arguments(call)
	return len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "electron" &&
		slices.ContainsFunc(declaration.Name().Elements(), func(element *ast.Node) bool {
			return element.PropertyName() == nil && ast.IsIdentifier(element.Name()) && element.Name().Text() == "app"
		})
}
