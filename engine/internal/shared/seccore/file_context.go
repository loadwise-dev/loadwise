package seccore

import (
	"cmp"
	pathpkg "path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	requestnodeshared "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Fixtures, mocks, examples and stories hold sample values on purpose, so security findings there
// are contextual.
var (
	sampleSourcePattern      = jsre.MustCompile(`(?:^|[/\\])(?:mocks?|examples?)[/\\]`, "i")
	ambiguousTestDirectory   = jsre.MustCompile(`(?:^|\/)(?:specs?|cypress)(?=\/)`, "gi")
	cypressSupportDirectory  = jsre.MustCompile(`(?:^|\/)cypress\/(?:support|component|integration)\/`, "i")
	storySourcePattern       = jsre.MustCompile(`\.stories\.[cm]?[jt]sx?$`, "i")
	nonProductionNames       = jsre.MustCompile(`^(?:isDev|isDevelopment|isTest|isLocal|debug|DEBUG)$`, "")
	endToEndWorkspacePattern = jsre.MustCompile(`(?:^|\/)e2e-[^/]+\/`, "i")
	endToEndImportPattern    = jsre.MustCompile(`^\.\/(?:tests?|mocks?|fixtures?)[-./]`, "i")
)

// TestSourceReason is the reason of a finding in a fixture, mock, example, story or test source.
const TestSourceReason = "Test or example source."

// resolveFile is path.resolve(file) for the engine's forward-slash paths; a relative file is taken from the working
// directory.
func resolveFile(currentDirectory string, file string) string {
	file = strings.ReplaceAll(file, "\\", "/")
	if strings.HasPrefix(file, "/") || len(file) >= 3 && file[1] == ':' && file[2] == '/' {
		return pathpkg.Clean(file)
	}
	return pathpkg.Clean(strings.TrimSuffix(strings.ReplaceAll(currentDirectory, "\\", "/"), "/") + "/" + file)
}

// isAbsoluteRelative is path.isAbsolute for the result of rule.RelativePosix (a Windows drive letter or a root).
func isAbsoluteRelative(relative string) bool {
	return strings.HasPrefix(relative, "/") || len(relative) >= 3 && relative[1] == ':' && relative[2] == '/'
}

// Relative to the folder being checked, wherever Loadwise is started, so a project that itself sits in an `examples/` folder
// keeps its findings while an example app inside the checked repository stays contextual. A file
// outside that folder is taken relative to its own project.
func relativeToCheckedFolder(fileSystem vfs.FS, currentDirectory string, file string) string {
	relative := rule.RelativePosix(cmp.Or(system.CheckedDirectory(fileSystem), currentDirectory), resolveFile(currentDirectory, file))
	if system.IsParentRelative(relative) || isAbsoluteRelative(relative) {
		return requestnodeshared.RelativeToProject(fileSystem, file, false)
	}
	return relative
}

// IsTestSource ports isTestSource(file). It reads the file system (project probes) and process.cwd(), so it takes
// them as leading parameters.
func IsTestSource(fileSystem vfs.FS, currentDirectory string, file string) bool {
	kind := sharedmisc.TestPathKindInProject(fileSystem, file, nil)
	return (kind != sharedmisc.TestPathNone && !directoryLabelOnly(fileSystem, file, kind)) ||
		requestnodeshared.IsSeedSource(fileSystem, file) ||
		sharedmisc.TestPathKindOf(relativeToCheckedFolder(fileSystem, currentDirectory, file)) == sharedmisc.TestPathFixture ||
		sampleSourcePattern.Test(relativeToCheckedFolder(fileSystem, currentDirectory, file)) ||
		sampleSourcePattern.Test(sharedmisc.WorkspaceScopedPath(fileSystem, file, nil)) ||
		storySourcePattern.Test(file)
}

// Specs and Cypress can be application directory names. Preserve contextual reporting when
// the path contains other test evidence or a conventional Cypress support directory. `kind` is the TS default
// parameter testPathKindInProject(file), evaluated by the caller.
func directoryLabelOnly(fileSystem vfs.FS, file string, kind sharedmisc.TestPathKind) bool {
	if kind != sharedmisc.TestPathTestDirectory && kind != sharedmisc.TestPathE2E {
		return false
	}
	scoped := sharedmisc.WorkspaceScopedPath(fileSystem, file, nil)
	withoutLabel := ambiguousTestDirectory.Replace(scoped, func(match *jsre.Match) string { return "" })
	return withoutLabel != scoped &&
		sharedmisc.TestPathKindOf(withoutLabel) == sharedmisc.TestPathNone &&
		!cypressSupportDirectory.Test(scoped)
}

// `process.env.NODE_ENV !== 'production'`, `NODE_ENV === 'development'` or a dev flag such as
// `isDev`.
func isNonProductionCondition(condition *ast.Node) bool {
	expression := callsyntax.SkipOuterExpressions(condition)
	if expression.Kind == ast.KindIdentifier || expression.Kind == ast.KindPropertyAccessExpression {
		var name string
		if expression.Kind == ast.KindIdentifier {
			name = expression.Text()
		} else {
			name = expression.Name().Text()
		}
		return nonProductionNames.Test(name)
	}
	if expression.Kind != ast.KindBinaryExpression {
		return false
	}
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindAmpersandAmpersandToken {
		return isNonProductionCondition(binary.Left) || isNonProductionCondition(binary.Right)
	}
	equality := operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken
	inequality := operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
	if !equality && !inequality {
		return false
	}
	environment, literal := binary.Right, binary.Left
	if ast.IsStringLiteralLike(binary.Right) {
		environment, literal = binary.Left, binary.Right
	}
	if !ast.IsStringLiteralLike(literal) || !strings.HasSuffix(nodeText(environment), "NODE_ENV") {
		return false
	}
	if inequality {
		return literal.Text() == "production"
	}
	return literal.Text() != "production"
}

// nodeText is node.getText() without a source file argument.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// True when `node` only runs on the branch of an if/conditional whose condition says the process is
// not production.
func underNonProductionGuard(node *ast.Node) bool {
	child := node
	for parent := tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind == ast.KindIfStatement || parent.Kind == ast.KindConditionalExpression {
			var condition, thenBranch *ast.Node
			if parent.Kind == ast.KindIfStatement {
				ifStatement := parent.AsIfStatement()
				condition, thenBranch = ifStatement.Expression, ifStatement.ThenStatement
			} else {
				conditional := parent.AsConditionalExpression()
				condition, thenBranch = conditional.Condition, conditional.WhenTrue
			}
			if child == thenBranch && isNonProductionCondition(condition) {
				return true
			}
		}
		if ast.IsFunctionLike(parent) {
			return false
		}
	}
	return false
}

// A prefixed workspace may also be an application. Require a local test dependency
// before classifying its supporting services as end-to-end fixtures.
func isEndToEndHelper(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	if !endToEndWorkspacePattern.Test(sharedmisc.WorkspaceScopedPath(fileSystem, sourceFile.FileName(), nil)) {
		return false
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ImportClause != nil && declaration.ImportClause.IsTypeOnly() {
			continue
		}
		if ast.IsStringLiteral(declaration.ModuleSpecifier) && endToEndImportPattern.Test(declaration.ModuleSpecifier.Text()) {
			return true
		}
	}
	return false
}

// FileContext is the object createFileContext returns: lazily resolved test-source facts of one file plus the
// non-production guard check.
type FileContext struct {
	context    *rule.Context
	testSource *bool
}

// resolveTestSource is the `resolveTestSource` closure of createFileContext.
func (fileContext *FileContext) resolveTestSource() bool {
	if fileContext.testSource != nil {
		return *fileContext.testSource
	}
	context := fileContext.context
	fileSystem := context.FS()
	currentDirectory := context.Scan.CurrentDirectory
	sourceFile := context.File
	resolved := IsTestSource(fileSystem, currentDirectory, sourceFile.FileName()) ||
		isEndToEndHelper(fileSystem, sourceFile) ||
		(sharedmisc.ClassifyExecutionContext(fileSystem, sourceFile, nil).Runtime == sharedmisc.RuntimeTestFixture &&
			!directoryLabelOnly(fileSystem, resolveFile(currentDirectory, sourceFile.FileName()),
				sharedmisc.TestPathKindInProject(fileSystem, resolveFile(currentDirectory, sourceFile.FileName()), nil)))
	fileContext.testSource = &resolved
	return resolved
}

// IsTestSource is the `isTestSource` getter (resolved once per file context in TS).
func (fileContext *FileContext) IsTestSource() bool {
	return fileContext.resolveTestSource()
}

// TestSourceReason is the `testSourceReason` getter: TestSourceReason for a test source, "" (TS undefined) otherwise.
func (fileContext *FileContext) TestSourceReason() string {
	if fileContext.resolveTestSource() {
		return TestSourceReason
	}
	return ""
}

// UnderNonProductionGuard is `underNonProductionGuard`: true when node only runs on the branch of an if/conditional
// whose condition says the process is not production.
func (fileContext *FileContext) UnderNonProductionGuard(node *ast.Node) bool {
	return underNonProductionGuard(node)
}

// CreateFileContext ports createFileContext(sourceFile); the source file, file system and process.cwd() come from
// context (context.File, context.FS(), context.Scan.CurrentDirectory).
func CreateFileContext(context *rule.Context) *FileContext {
	return &FileContext{context: context}
}
