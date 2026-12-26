package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	testFolderReason  = "This file belongs to a package in the test folder of the project."
	storyReason       = "Storybook stories render a component with sample props and never run in the application."
	testLibraryReason = "This module imports a test framework, so it is test support and not production code."
	testDoubleReason  = "This statement creates test doubles with the Jest or Vitest mock API, so it only runs in tests."
)

var (
	// Within its own package, a workspace such as `test/apps/shop` looks like production code. A deeper folder is no
	// proof: `libs/test/runner` can be the product.
	rootTestFolder      = jsre.MustCompile(`^(?:tests?|e2e)\/`, "")
	testFrameworkModule = jsre.MustCompile(`^(?:vitest|@jest\/globals|@testing-library\/.+)$`, "")
	mockAPI             = jsre.MustCompile(`^(?:fn|mock|doMock|unmock|spyOn|mocked|stubGlobal|useFakeTimers|advanceTimersByTime)$`, "")
	// Production code can ask whether a test runner is present, and then the mock API proves nothing about the module.
	testRunnerProbe = jsre.MustCompile(`\btypeof (?:jest|vi)\b|\bimport\.meta\.vitest\b|\b(?:JEST_WORKER_ID|VITEST)\b`, "")
)

func mayUseTestFramework(text string) bool {
	return strings.Contains(text, "vi.") || strings.Contains(text, "vitest") || strings.Contains(text, "jest") ||
		strings.Contains(text, "@testing-library/")
}

// testSupport answers for one file, so a module with many type escapes is read once.
type testSupport struct {
	source *ast.SourceFile
	// moduleReason covers the whole file; mayMock is whether a statement can still be a test double.
	moduleReason string
	mayMock      bool
	mocks        map[*ast.Node]bool
}

// testSupportOf looks for code that no production module can hold. A file name or a nested folder alone proves
// nothing: application code can import a module named after tests.
func testSupportOf(fileSystem vfs.FS, source *ast.SourceFile, file string) *testSupport {
	support := &testSupport{source: source, mocks: map[*ast.Node]bool{}}
	switch {
	case storyFile.Test(file):
		support.moduleReason = storyReason
	case rootTestFolder.Test(file):
		support.moduleReason = testFolderReason
	case !mayUseTestFramework(source.Text()) || testRunnerProbe.Test(source.Text()):
	case importsTestFramework(source):
		if !shipsTestTools(fileSystem, tspath.GetDirectoryPath(source.FileName())) {
			support.moduleReason = testLibraryReason
		}
	default:
		support.mayMock = !declaresTestGlobal(source)
	}
	return support
}

// reasonFor explains a type escape in test code, or is "".
func (support *testSupport) reasonFor(node *ast.Node) string {
	if support.moduleReason != "" || !support.mayMock {
		return support.moduleReason
	}
	statement := tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		return ancestor.Parent != nil && ast.IsSourceFile(ancestor.Parent)
	})
	if statement == nil {
		return ""
	}
	mocks, known := support.mocks[statement]
	if !known {
		mocks = callsMockAPI(statement)
		support.mocks[statement] = mocks
	}
	if mocks {
		return testDoubleReason
	}
	return ""
}

// shipsTestTools is whether the package of the folder is published for the tests of other projects: it leaves the
// framework to them as a peer. Its helpers are the product.
func shipsTestTools(fileSystem vfs.FS, directory string) bool {
	manifest, _ := nearest(fileSystem, directory, func(folder string) (map[string]any, bool) {
		contents := readJson(fileSystem, tspath.CombinePaths(folder, "package.json"))
		return contents, contents != nil
	})
	if manifest["private"] == true {
		return false
	}
	peers, _ := manifest["peerDependencies"].(map[string]any)
	for name := range peers {
		if testFrameworkModule.Test(name) {
			return true
		}
	}
	return false
}

func importsTestFramework(source *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) ||
			!testFrameworkModule.Test(statement.ModuleSpecifier().Text()) {
			continue
		}
		if !importsOnlyTypes(statement) {
			return true
		}
	}
	return false
}

// importsOnlyTypes is true for an import that is erased, which leaves no trace of the module at run time.
func importsOnlyTypes(statement *ast.Node) bool {
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return false
	}
	bindings := clause.AsImportClause().NamedBindings
	if clause.IsTypeOnly() || clause.Name() != nil || bindings == nil || !ast.IsNamedImports(bindings) {
		return clause.IsTypeOnly()
	}
	for _, element := range bindings.Elements() {
		if !element.IsTypeOnly() {
			return false
		}
	}
	return true
}

func callsMockAPI(statement *ast.Node) bool {
	return maintanalysis.SearchNodes(statement, func(node *ast.Node) model.WalkStep {
		if !ast.IsPropertyAccessExpression(node) || !isTestGlobal(node.Expression()) || !mockAPI.Test(node.Name().Text()) {
			return model.WalkStepContinue
		}
		return model.WalkStepStop
	})
}

func isTestGlobal(node *ast.Node) bool {
	return ast.IsIdentifier(node) && (node.Text() == "jest" || node.Text() == "vi")
}

func declaresTestGlobal(source *ast.SourceFile) bool {
	return declaresValue(source, "jest") || declaresValue(source, "vi")
}
