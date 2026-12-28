package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Calls whose output is shaped for a particular reader, or in a setting where printing is expected.
const (
	colouredOutputReason     = "This message is coloured with a terminal colour library and the project has no logger, so it is written for a person watching the terminal."
	testSupportReason        = "This file belongs to a test support package or folder, so its output is read in test runs."
	developmentProgramReason = "This file is a development server or a data seeding program, which a developer runs and watches."
)

var (
	developmentServerFile = jsre.MustCompile(`(?:^|/)dev[-_.]?server\.[cm]?[jt]sx?$`, "i")
	seedFile              = jsre.MustCompile(`(?:^|/)seed\.[cm]?[jt]sx?$`, "i")
	testSupportFolder     = jsre.MustCompile(`(?:^|/)test[-_](?:utils?|utilities|helpers?|support)/`, "i")
	testSupportPackage    = jsre.MustCompile(`(?:^|[-/])test[-_](?:utils?|utilities|helpers?|support)$`, "i")
)

var colourModules = []string{"chalk", "picocolors", "kleur", "colorette", "ansi-colors", "yoctocolors", "colors/safe"}

// isColouredOutput is `console.log(chalk.green(...))`. Errors and warnings stay: colour does not say who handles them.
func isColouredOutput(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, call *ast.Node, method string) bool {
	arguments := tsx.Arguments(call)
	if (method != "log" && method != "info") || len(arguments) == 0 {
		return false
	}
	painted := unwrapParentheses(arguments[0])
	if !ast.IsCallExpression(painted) {
		return false
	}
	painter := tsx.Unreparse(painted.Expression())
	for ast.IsPropertyAccessExpression(painter) || ast.IsCallExpression(painter) {
		painter = tsx.Unreparse(painter.Expression())
	}
	if !ast.IsIdentifier(painter) || hasLocalBinding(hoisted, call, painter.Text(), sourceFile.AsNode()) {
		return false
	}
	return slices.ContainsFunc(moduleBindings(sourceFile), func(binding moduleBinding) bool {
		return binding.local == painter.Text() && slices.Contains(colourModules, binding.module)
	})
}

// isDevelopmentProgram is a development server or a seed file that is run by itself. A module that only exports can be
// part of the application: a service that starts development servers for its users, or a seed run at every start.
func isDevelopmentProgram(sourceFile *ast.SourceFile, file string) bool {
	isSeed := seedFile.Test(file)
	if !isSeed && !developmentServerFile.Test(file) {
		return false
	}
	if strings.Contains(sourceFile.Text(), "module.exports") || strings.Contains(sourceFile.Text(), "exports.") {
		return false
	}
	return !exportsSomething(sourceFile) || isSeed && keepsMainPrivate(sourceFile)
}

// keepsMainPrivate is a module whose `if (require.main === module)` block starts only functions that it does not
// export, so nothing else can start the same work.
func keepsMainPrivate(sourceFile *ast.SourceFile) bool {
	exported := map[string]bool{}
	var guarded *ast.Node
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExportDeclaration(statement) || ast.IsExportAssignment(statement) {
			return false
		}
		if ast.IsIfStatement(statement) && asksForMainModule(sourceFile, statement.Expression()) {
			guarded = statement.AsIfStatement().ThenStatement
		}
		if !tsx.HasModifier(statement, ast.KindExportKeyword) {
			continue
		}
		if ast.IsVariableStatement(statement) {
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				exported[loggerCandidateName(declaration)] = true
			}
		} else if statement.Name() != nil {
			exported[statement.Name().Text()] = true
		}
	}
	return guarded != nil && !maintanalysis.SearchNodes(guarded, func(node *ast.Node) model.WalkStep {
		if ast.IsIdentifier(node) && exported[node.Text()] {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// isTestSupport is a folder such as `test-utils/`, or a package that holds the test helpers of others.
func isTestSupport(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) bool {
	if testSupportFolder.Test(file) {
		return true
	}
	directory := tspath.GetDirectoryPath(system.NormalizeSlashes(sourceFile.FileName()))
	return remembered(fileSystem, "test-support-package", directory, func(files vfs.FS, folder string) bool {
		root, found := frontendlifecycle.NearestPackageRoot(files, folder)
		return found && isTestSupportPackage(packageName(files, root), root)
	})
}

// isTestSupportPackage is `@scope/test-utils`, or the `@scope/core-testing` that lies in the folder of `core`. The word
// alone is no proof: `ab-testing` and `load-testing` are products.
func isTestSupportPackage(name, root string) bool {
	if testSupportPackage.Test(name) {
		return true
	}
	tested, isTesting := strings.CutSuffix(name[strings.LastIndexByte(name, '/')+1:], "-testing")
	return isTesting && tspath.GetBaseFileName(root) == "testing" && tspath.GetBaseFileName(tspath.GetDirectoryPath(root)) == tested
}

// packageName is "" for a manifest without a readable name.
func packageName(fileSystem vfs.FS, root string) string {
	parsed, err := system.ParseJsonFileOrdered(fileSystem, tspath.CombinePaths(root, "package.json"))
	manifest, isObject := parsed.(*jskit.Map[string, any])
	if err != nil || !isObject {
		return ""
	}
	value, _ := manifest.Get("name")
	name, _ := value.(string)
	return name
}
