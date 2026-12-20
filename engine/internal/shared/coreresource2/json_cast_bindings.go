// Port of lib/reliability/json-cast-bindings.ts.
// Lexical lookups the JSON-cast check uses to resolve a name to its declaring scope without a type checker,
// so the check also works on a source file read in isolation.
package coreresource2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func BindsName(name *ast.Node, text string) bool {
	if name.Kind == ast.KindIdentifier {
		return name.Text() == text
	}
	for _, element := range name.AsBindingPattern().Elements.Nodes {
		// An array binding hole is a nameless binding element here and an omitted expression in TypeScript.
		if element.Kind != ast.KindOmittedExpression && element.Name() != nil && BindsName(element.Name(), text) {
			return true
		}
	}
	return false
}

// The innermost declaration `identifier` refers to in its file; undefined for a global.
// checker is nil where the TS omits it. Returns nil where the TS returns undefined.
func BindingOf(identifier *ast.Node, checker *checker.Checker) *ast.Node {
	// Boundary checks have a program. Use its index instead of scanning the same lexical scopes for every parse.
	if checker != nil {
		declaration := firstDeclaration(checker.GetSymbolAtLocation(identifier))
		if declaration == nil || sourceFileOf(declaration) != sourceFileOf(identifier) {
			return nil
		}
		if importDeclaration := tsx.FindAncestor(declaration, ast.IsImportDeclaration); importDeclaration != nil {
			return importDeclaration
		}
		return declaration
	}
	for scope := parentOf(identifier); scope != nil; scope = parentOf(scope) {
		if declaration := bindingInScope(scope, identifier.Text()); declaration != nil {
			return declaration
		}
	}
	return nil
}

func declarationBinding(declarations []*ast.Node, text string) *ast.Node {
	for _, declaration := range declarations {
		if (declaration.Kind == ast.KindVariableDeclaration || declaration.Kind == ast.KindParameter) && BindsName(declaration.Name(), text) {
			return declaration
		}
	}
	return nil
}

// `var` declarations hoist to the enclosing function or file, whatever block they sit in.
func hoistedVarBinding(scope *ast.Node, text string) *ast.Node {
	var found *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found != nil || (node != scope && ast.IsFunctionLike(node)) {
			return
		}
		if node.Kind == ast.KindVariableDeclarationList && node.Flags&ast.NodeFlagsBlockScoped == 0 {
			found = declarationBinding(node.AsVariableDeclarationList().Declarations.Nodes, text)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return found
}

func statementBinding(statement *ast.Node, text string) *ast.Node {
	if statement.Kind == ast.KindVariableStatement {
		return declarationBinding(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, text)
	}
	if statement.Kind == ast.KindFunctionDeclaration || statement.Kind == ast.KindClassDeclaration {
		if name := statement.Name(); name != nil && name.Text() == text {
			return statement
		}
	}
	if statement.Kind != ast.KindImportDeclaration || statement.AsImportDeclaration().ImportClause == nil {
		return nil
	}
	clause := statement.AsImportDeclaration().ImportClause
	named := clause.AsImportClause().NamedBindings
	importsName := false
	if name := clause.Name(); name != nil && name.Text() == text {
		importsName = true
	} else if named != nil && named.Kind == ast.KindNamespaceImport {
		importsName = named.Name().Text() == text
	} else if named != nil {
		for _, item := range named.AsNamedImports().Elements.Nodes {
			if item.Name().Text() == text {
				importsName = true
				break
			}
		}
	}
	if importsName {
		return statement
	}
	return nil
}

func firstStatementBinding(statements []*ast.Node, text string) *ast.Node {
	for _, statement := range statements {
		if binding := statementBinding(statement, text); binding != nil {
			return binding
		}
	}
	return nil
}

// The declaration that `text` binds to directly inside one lexical scope, if any.
func bindingInScope(scope *ast.Node, text string) *ast.Node {
	if ast.IsFunctionLike(scope) {
		if binding := declarationBinding(tsx.Parameters(scope), text); binding != nil {
			return binding
		}
		return hoistedVarBinding(scope, text)
	}
	if scope.Kind == ast.KindSourceFile || scope.Kind == ast.KindBlock || scope.Kind == ast.KindModuleBlock {
		if own := firstStatementBinding(statementsOf(scope), text); own != nil {
			return own
		}
		if scope.Kind == ast.KindSourceFile {
			return hoistedVarBinding(scope, text)
		}
		return nil
	}
	if scope.Kind == ast.KindCaseBlock {
		statements := []*ast.Node{}
		for _, clause := range scope.AsCaseBlock().Clauses.Nodes {
			statements = append(statements, clause.Statements()...)
		}
		return firstStatementBinding(statements, text)
	}
	if scope.Kind == ast.KindCatchClause {
		if declaration := scope.AsCatchClause().VariableDeclaration; declaration != nil {
			return declarationBinding([]*ast.Node{declaration}, text)
		}
		return nil
	}
	var initializer *ast.Node
	switch scope.Kind {
	case ast.KindForStatement:
		initializer = scope.AsForStatement().Initializer
	case ast.KindForInStatement, ast.KindForOfStatement:
		initializer = scope.AsForInOrOfStatement().Initializer
	}
	if initializer == nil || initializer.Kind != ast.KindVariableDeclarationList {
		return nil
	}
	return declarationBinding(initializer.AsVariableDeclarationList().Declarations.Nodes, text)
}

// Resolves `schema` to the innermost binding in scope at the reference, then accepts it only when it is
// `const schema = { ... }`, so a shadowing parameter or variable never borrows another scope's schema.
// Returns nil where the TS returns undefined.
func ConstObjectNamed(identifier *ast.Node) *ast.Node {
	if identifier.Kind != ast.KindIdentifier {
		return nil
	}
	for scope := parentOf(identifier); scope != nil; scope = parentOf(scope) {
		declaration := bindingInScope(scope, identifier.Text())
		if declaration == nil {
			continue
		}
		if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
			return nil
		}
		isConst := declaration.Parent.Flags&ast.NodeFlagsConst != 0
		if isConst && declaration.Initializer() != nil {
			return ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		}
		return nil
	}
	return nil
}
