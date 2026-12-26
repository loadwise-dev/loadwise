package quality

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var electronBuilderConfigName = jsre.MustCompile(`^electron-builder\.[cm]?[jt]s$`, "")

// isElectronBuilderConfig recognises the file electron-builder loads by default. The tool looks for it beside the
// package manifest only, so a module of the same name deeper in the sources is ordinary code.
func isElectronBuilderConfig(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	file := sourceFile.FileName()
	return electronBuilderConfigName.Test(tspath.GetBaseFileName(file)) &&
		fileSystem.FileExists(tspath.CombinePaths(tspath.GetDirectoryPath(file), "package.json"))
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
