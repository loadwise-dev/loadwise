// Port of lib/reliability/types/parse-failure.ts.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

type Scan struct {
	SourceFile *ast.SourceFile
	Checker    *checker.Checker
	Ids        *jskit.Map[*ast.Node, int]
	References *jskit.Map[*ast.Node, []*ast.Node]
	CallSites  *jskit.Map[*ast.Node, []*ast.Node]
	Wrappers   *jskit.Map[*ast.Node, []int]
}

type Write struct {
	// Call is a CallExpression.
	Call *ast.Node
	Path *ast.Node
	Keys *jskit.Set[string]
}

type Site struct {
	Report *ast.Node
	Path   *ast.Node
	// Owner is a FunctionLikeDeclaration; nil when undefined.
	Owner *ast.Node
	// Region: writes here run only when the read succeeded.
	Region *ast.Node
	// Fallback: writes here run only when it failed.
	Fallback      *ast.Node
	Guards        *jskit.Map[*ast.Node, bool]
	AsyncFallback bool
	// Continues: the default goes on to the code after `Region` in `Owner`.
	Continues bool
	// ReturnsDefault: `Owner` hands the default to its callers.
	ReturnsDefault bool
	// ModuleState: the default is kept outside `Owner`, where any function of the module can write it.
	ModuleState bool
	Names       []string
}
