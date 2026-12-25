package queryloopsrequest

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// The path of a file below a script folder; the first group is the folder that holds the script folder.
	scriptFolder      = jsre.MustCompile(`^(.*)/(?:scripts?|tools?|tooling)/`, "")
	commonJsExport    = jsre.MustCompile(`\bexports\b`, "")
	standaloneScripts = rule.NewKey[bool]("queryloopsrequest.standaloneScripts")
)

func exportsNothing(sourceFile *ast.SourceFile) bool {
	if commonJsExport.Test(sourceFile.Text()) {
		return false
	}
	return !slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsExportDeclaration(statement) || ast.IsExportAssignment(statement) ||
			ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
	})
}

// `scripts/` beside package.json holds the package's own scripts. Deeper in the sources the same name is often a
// folder of application code.
func isInPackageScriptFolder(context *rule.Context, fileName string) bool {
	folder := scriptFolder.Exec(fileName)
	if folder == nil {
		return false
	}
	owner, _ := folder.Group(1)
	return context.FS().FileExists(owner + "/package.json")
}

// loadsModules tells a Node script from a classic browser script, which loads nothing.
func loadsModules(sourceFile *ast.SourceFile) bool {
	return len(sourceFile.Imports()) > 0 || strings.Contains(sourceFile.Text(), "require(")
}

// runsAsScript reports a file started from a command line: package.json or a shebang says so, or it lies where
// scripts lie, or is named like one, and exports nothing that application code could call.
// A file that listens for connections answers requests however it is started.
func runsAsScript(call *ast.Node, context *rule.Context) bool {
	if requestsources.EnclosingRequestHandler(call) != nil {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(call)
	return standaloneScripts.InFile(context, func() bool {
		if strings.Contains(sourceFile.Text(), ".listen(") {
			return false
		}
		fileName := system.NormalizeSlashes(sourceFile.FileName())
		execution := sharedmisc.ClassifyExecutionContextOf(context, sourceFile, context.Program.TS)
		if slices.Contains(execution.Reasons, "node shebang") || slices.Contains(execution.Reasons, "package.json bin entry") ||
			sharedmisc.IsPackageToolingEntry(context.FS(), fileName) {
			return true
		}
		named := requestnode.IsOneOffTaskFile(call, requestnode.RootRelativePath(context.FS(), fileName))
		return (named || isInPackageScriptFolder(context, fileName)) && loadsModules(sourceFile) && exportsNothing(sourceFile)
	})
}
