// Lexical lookup of the declaration an identifier refers to, so constants resolve through real scoping.
package securitybindings

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// LexicalDeclarationKind is `kind` of the TypeScript LexicalDeclaration union.
type LexicalDeclarationKind string

const (
	LexicalDeclarationKindConst LexicalDeclarationKind = "const"
	LexicalDeclarationKindOther LexicalDeclarationKind = "other"
)

// LexicalDeclaration is `{ kind: 'const'; initializer: Expression } | { kind: 'other' }`; Initializer is set only for
// the const kind.
type LexicalDeclaration struct {
	Kind        LexicalDeclarationKind
	Initializer *ast.Node
}

// other is OTHER of the TypeScript: a fresh value each time, so no caller can change a shared one.
func other() *LexicalDeclaration {
	return &LexicalDeclaration{Kind: LexicalDeclarationKindOther}
}

// bindingElements is `name.elements` of a binding pattern.
func bindingElements(name *ast.Node) []*ast.Node {
	return name.Elements()
}

// isHole is `ts.isOmittedExpression(element)` of an array binding hole, which typescript-go spells as a binding
// element without a name.
func isHole(element *ast.Node) bool {
	return ast.IsOmittedExpression(element) || element.Name() == nil
}

func bindingDeclaresName(name *ast.Node, target string) bool {
	if ast.IsIdentifier(name) {
		return name.Text() == target
	}
	for _, element := range bindingElements(name) {
		if !isHole(element) && bindingDeclaresName(element.Name(), target) {
			return true
		}
	}
	return false
}

func addBindingNames(name *ast.Node, names map[string]bool) {
	if ast.IsIdentifier(name) {
		names[name.Text()] = true
		return
	}
	for _, element := range bindingElements(name) {
		if !isHole(element) {
			addBindingNames(element.Name(), names)
		}
	}
}

// hoistedVarNames is the `var` names of a scope. `var` is function-scoped, so it can sit in a nested block; nested
// functions have their own scope. The TypeScript memoises the set per scope node; the set depends only on the scope's
// own syntax, so it is computed on each call here (the callers have no context to hold a cache).
func hoistedVarNames(root *ast.Node) map[string]bool {
	names := map[string]bool{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node != root && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsVariableDeclarationList(node) && node.Flags&ast.NodeFlagsBlockScoped == 0 {
			for _, declaration := range node.AsVariableDeclarationList().Declarations.Nodes {
				addBindingNames(declaration.Name(), names)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return names
}

// A lookup asks every scope around an identifier, so the text is searched for the keyword before the scope is walked.
func declaresHoistedVar(root *ast.Node, target string) bool {
	if file := ast.GetSourceFileOfNode(root); file != nil && !strings.Contains(file.Text()[root.Pos():root.End()], "var") {
		return false
	}
	return hoistedVarNames(root)[target]
}

func hasMergedNamespace(declaration *ast.Node) bool {
	container := tsx.Parent(declaration)
	if !ast.IsSourceFile(container) && !ast.IsModuleBlock(container) && !ast.IsBlock(container) {
		return false
	}
	for _, statement := range tsx.Statements(container) {
		if statement != declaration &&
			ast.IsModuleDeclaration(statement) &&
			ast.IsIdentifier(statement.Name()) &&
			ast.IsIdentifier(declaration.Name()) &&
			statement.Name().Text() == declaration.Name().Text() {
			return true
		}
	}
	return false
}

func declarationFromList(list *ast.Node, target string) *LexicalDeclaration {
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if !bindingDeclaresName(declaration.Name(), target) {
			continue
		}
		initializer := tsx.Unreparse(declaration.Initializer())
		isConstBinding := list.Flags&ast.NodeFlagsConst != 0 && ast.IsIdentifier(declaration.Name()) && initializer != nil
		if isConstBinding {
			return &LexicalDeclaration{Kind: LexicalDeclarationKindConst, Initializer: initializer}
		}
		return other()
	}
	return nil
}

func declarationInFunction(function *ast.Node, target string) *LexicalDeclaration {
	if function.FunctionLikeData() != nil {
		for _, parameter := range tsx.Parameters(function) {
			if bindingDeclaresName(parameter.Name(), target) {
				return other()
			}
		}
	}
	if ast.IsFunctionExpression(function) && function.Name() != nil && function.Name().Text() == target {
		return other()
	}
	if body := function.Body(); body != nil && declaresHoistedVar(body, target) {
		return other()
	}
	return nil
}

func declarationInLoopHead(loop *ast.Node, target string) *LexicalDeclaration {
	initializer := loop.Initializer()
	if initializer == nil || !ast.IsVariableDeclarationList(initializer) {
		return nil
	}
	return declarationFromList(initializer, target)
}

func declarationInStatement(statement *ast.Node, target string) *LexicalDeclaration {
	if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == target {
		return other()
	}
	if ast.IsImportEqualsDeclaration(statement) && statement.Name().Text() == target {
		return other()
	}
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	return declarationFromList(statement.AsVariableStatement().DeclarationList, target)
}

func declarationInScope(scope *ast.Node, target string) *LexicalDeclaration {
	var statements []*ast.Node
	if ast.IsCaseBlock(scope) {
		for _, clause := range scope.AsCaseBlock().Clauses.Nodes {
			statements = append(statements, tsx.Statements(clause)...)
		}
	} else {
		statements = scopeStatements(scope)
	}
	for _, statement := range statements {
		if found := declarationInStatement(statement, target); found != nil {
			return found
		}
	}
	if ast.IsSourceFile(scope) && declaresHoistedVar(scope, target) {
		return other()
	}
	// Merged namespaces share exported members across blocks, so an outer lookup could pick an unrelated binding.
	if ast.IsModuleBlock(scope) && hasMergedNamespace(tsx.Parent(scope)) {
		return other()
	}
	return nil
}

func scopeStatements(scope *ast.Node) []*ast.Node {
	if ast.IsBlock(scope) || ast.IsModuleBlock(scope) || ast.IsSourceFile(scope) {
		return tsx.Statements(scope)
	}
	return nil
}

func declarationInCatch(clause *ast.Node, target string) *LexicalDeclaration {
	variable := clause.AsCatchClause().VariableDeclaration
	if variable != nil && bindingDeclaresName(variable.Name(), target) {
		return other()
	}
	return nil
}

func declarationAtNode(node *ast.Node, target string) *LexicalDeclaration {
	if ast.IsFunctionLike(node) {
		return declarationInFunction(node, target)
	}
	if ast.IsForStatement(node) || ast.IsForOfStatement(node) || ast.IsForInStatement(node) {
		return declarationInLoopHead(node, target)
	}
	if ast.IsBlock(node) || ast.IsModuleBlock(node) || ast.IsSourceFile(node) || ast.IsCaseBlock(node) {
		return declarationInScope(node, target)
	}
	if ast.IsCatchClause(node) {
		return declarationInCatch(node, target)
	}
	return nil
}

// FindLexicalDeclaration is the declaration `identifier` refers to by lexical scoping; nil when it is an import, a
// global or not found.
func FindLexicalDeclaration(identifier *ast.Node) *LexicalDeclaration {
	for current := tsx.Parent(identifier); current != nil; current = tsx.Parent(current) {
		if found := declarationAtNode(current, identifier.Text()); found != nil {
			return found
		}
	}
	return nil
}

func declaresVar(list *ast.Node, target string) bool {
	if list == nil || !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsBlockScoped != 0 {
		return false
	}
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if bindingDeclaresName(declaration.Name(), target) {
			return true
		}
	}
	return false
}

// A `var` in a block or loop head belongs to the enclosing function, which finds it through the hoisted-var walk, so
// the block is not the binding's scope.
func hoistsOutOf(node *ast.Node, target string) bool {
	if ast.IsForStatement(node) || ast.IsForOfStatement(node) || ast.IsForInStatement(node) {
		return declaresVar(node.Initializer(), target)
	}
	var statements []*ast.Node
	if ast.IsCaseBlock(node) {
		for _, clause := range node.AsCaseBlock().Clauses.Nodes {
			statements = append(statements, tsx.Statements(clause)...)
		}
	} else if ast.IsBlock(node) {
		statements = tsx.Statements(node)
	}
	for _, statement := range statements {
		if ast.IsVariableStatement(statement) && declaresVar(statement.AsVariableStatement().DeclarationList, target) {
			return true
		}
	}
	return false
}

// BindingScopeOf is the node whose scope owns the binding `identifier` names, so two identifiers of the same name
// refer to one binding exactly when they share it. Nil for imports and globals.
func BindingScopeOf(identifier *ast.Node) *ast.Node {
	for current := tsx.Parent(identifier); current != nil; current = tsx.Parent(current) {
		if declarationAtNode(current, identifier.Text()) != nil && !hoistsOutOf(current, identifier.Text()) {
			return current
		}
	}
	return nil
}
