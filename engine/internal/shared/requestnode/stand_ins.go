// Stand-ins for the parts of Node's `path` module that no unit exports yet, plus helpers this package uses everywhere.
package requestnode

import (
	pathpkg "path"
	"strings"
	"unicode"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// skipOuterExpressions is ts.skipOuterExpressions(node): parentheses, assertions and non-null operators.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// parentDirectory is path.dirname for a slash-separated absolute path; a root is its own parent.
func parentDirectory(directory string) string {
	index := strings.LastIndexByte(directory, '/')
	switch {
	case index < 0:
		return directory
	case index == 0:
		return "/"
	case strings.HasSuffix(directory[:index], ":"):
		return directory[:index+1]
	}
	return directory[:index]
}

// baseName is path.basename.
func baseName(file string) string {
	return file[strings.LastIndexByte(file, '/')+1:]
}

// joinPath is path.join(directory, name) for a plain entry name.
func joinPath(directory string, name string) string {
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}

// isAbsolutePath is path.isAbsolute for slash-separated paths, with a Windows drive letter or without.
func isAbsolutePath(file string) bool {
	if strings.HasPrefix(file, "/") {
		return true
	}
	return len(file) >= 3 && file[1] == ':' && file[2] == '/' && unicode.IsLetter(rune(file[0]))
}

// resolvePath is path.resolve(entry) against the working directory.
func resolvePath(workingDirectory string, entry string) string {
	entry = system.NormalizeSlashes(entry)
	if isAbsolutePath(entry) {
		return pathpkg.Clean(entry)
	}
	return pathpkg.Clean(joinPath(workingDirectory, entry))
}

// packageTypeCheckerKey holds the context's isPackageType, which the TypeScript creates once per rule context.
var packageTypeCheckerKey = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("requestnode.packageTypeChecker")

// isPackageType is `context.isPackageType(node, packages, typeNames)`.
// TODO(F-scan-program): the foundation should expose isPackageType on the rule context.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	create := func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	}
	if context.Program == nil {
		return create()(node, packages, typeNames)
	}
	return packageTypeCheckerKey.InProgram(context.Program, create)(node, packages, typeNames)
}

// declaredInPackage is declaredInPackage(node, context.checker, packages).
func declaredInPackage(context *rule.Context, node *ast.Node, packages []string) bool {
	return perfanalysis.DeclaredInPackage(context.FS(), node, context.Checker, packages)
}

// expressionOf is node.expression as TypeScript has it, without the casts typescript-go synthesizes from JSDoc.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// argumentAt is call.arguments[index]; nil when the call has no such argument.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}
