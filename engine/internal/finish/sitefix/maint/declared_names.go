package maint

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// declaredNames are the declarations of a file by the name they bind, read once: a duplicate fix asks for every copy
// whether its file already binds the kept name, and walking the file for each copy is the square of a large file.
type declaredNames struct {
	once sync.Once
	// byName is nil when a node was reached from a node that is not its parent (below a JSDoc cast), so the parents of
	// a declaration do not say which nodes the walk went through.
	byName map[string][]*ast.Node
}

func (names *declaredNames) read(source *ast.SourceFile) {
	byName := map[string][]*ast.Node{}
	var strayed func(node *ast.Node) bool
	strayed = func(node *ast.Node) bool {
		if name, binds := boundName(node); binds {
			byName[name] = append(byName[name], node)
		}
		return someChild(node, func(child *ast.Node) bool { return child.Parent != node || strayed(child) })
	}
	if !strayed(source.AsNode()) {
		names.byName = byName
	}
}

// boundName is the identifier a declaration binds; false for any other node.
func boundName(node *ast.Node) (string, bool) {
	switch node.Kind {
	case ast.KindVariableDeclaration, ast.KindFunctionDeclaration, ast.KindClassDeclaration, ast.KindParameter,
		ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindEnumDeclaration,
		ast.KindBindingElement, ast.KindFunctionExpression, ast.KindClassExpression:
		if declared := node.Name(); declared != nil && ast.IsIdentifier(declared) {
			return declared.Text(), true
		}
	}
	return "", false
}

// bindingDeclared: a local name that an import or a top-level declaration would clash with. A declaration inside
// except does not count.
func (r *run) bindingDeclared(source *ast.SourceFile, name string, except *ast.Node) bool {
	names := &r.fileState(source).declared
	names.once.Do(func() { names.read(source) })
	if names.byName == nil {
		return bindingDeclaredByWalk(source, name, except)
	}
	for _, declaration := range names.byName[name] {
		if !inside(declaration, except) {
			return true
		}
	}
	return false
}

// inside: node is ancestor or below it.
func inside(node *ast.Node, ancestor *ast.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current == ancestor {
			return true
		}
	}
	return false
}

func bindingDeclaredByWalk(source *ast.SourceFile, name string, except *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node == except {
			return false
		}
		if declared, binds := boundName(node); binds && declared == name {
			return true
		}
		return someChild(node, visit)
	}
	return visit(source.AsNode())
}
