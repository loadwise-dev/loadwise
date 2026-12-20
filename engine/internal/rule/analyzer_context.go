package rule

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// SetAnalyzerContext stores the analyzer's own rule context for this file (PerformanceRuleContext,
// SecurityRuleContext, ...), so that an entry reads the one context its analyzer built instead of building a private
// copy. The analyzer calls it once per file, before the first entry runs.
func (c *Context) SetAnalyzerContext(value any) {
	c.analyzer = value
}

// AnalyzerContext is the value SetAnalyzerContext stored, nil before the analyzer stored one.
func (c *Context) AnalyzerContext() any {
	return c.analyzer
}

// AnalyzerContextOf reads the analyzer's rule context as the type the entry expects. It is the zero value of T when
// the analyzer stored nothing or stored another type.
func AnalyzerContextOf[T any](context *Context) T {
	value, _ := context.analyzer.(T)
	return value
}

// PackageTypeTest is `context.isPackageType(node, packages, typeNames?)` of the performance and security rule
// contexts: whether the type of the node is declared by one of the packages. Pass nil for the TypeScript `undefined`
// typeNames.
type PackageTypeTest = func(node *ast.Node, packages []string, typeNames []string) bool

// PackageTypeFactory builds the test for one file and checker: createPackageTypeChecker(checker) of
// lib/performance/analysis/package-types.ts.
type PackageTypeFactory = func(fileSystem vfs.FS, typeChecker *checker.Checker) PackageTypeTest

// packageTypeFactory is set once, by the link file that connects this package to perfanalysis (which imports rule, so
// rule cannot import it back).
var packageTypeFactory PackageTypeFactory

var packageTypeTests = NewKey[PackageTypeTest]("rule.isPackageType")

// SetPackageTypeFactory installs createPackageTypeChecker. Call it from an init function; a second call panics.
func SetPackageTypeFactory(factory PackageTypeFactory) {
	if packageTypeFactory != nil {
		panic("rule.SetPackageTypeFactory: called twice")
	}
	packageTypeFactory = factory
}

// IsPackageType is `context.isPackageType(node, packages, typeNames?)`. The test, with its per-node type cache, is
// created once per file and shared by every entry and analyzer step that asks on this context. A standalone context
// has no checker, so nothing is from a package there.
func (c *Context) IsPackageType(node *ast.Node, packages []string, typeNames []string) bool {
	if c.Checker == nil {
		return false
	}
	if packageTypeFactory == nil {
		panic("rule.Context.IsPackageType: no package type factory is installed (rule.SetPackageTypeFactory)")
	}
	test := packageTypeTests.InFile(c, func() PackageTypeTest {
		return packageTypeFactory(c.FS(), c.Checker)
	})
	return test(node, packages, typeNames)
}
