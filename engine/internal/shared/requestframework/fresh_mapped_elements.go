// Port of lib/performance/request/fresh-mapped-elements.ts.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ITERATION_VIEWS of fresh-mapped-elements.ts: a membership set, never written after initialisation.
var iterationViews = map[string]bool{"entries": true, "values": true}

func isConstDeclaration(declaration *ast.Node) bool {
	return declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		declaration.Parent.Flags&ast.NodeFlagsBlockScoped == ast.NodeFlagsConst
}

// elementLoop is the `{ loop, viaEntries }` object loopOfElement returns.
type elementLoop struct {
	loop       *ast.Node
	viaEntries bool
}

// `for (const element of list)` or `for (const [index, element] of list.entries())`.
func loopOfElement(declaration *ast.Node) *elementLoop {
	if declaration == nil {
		return nil
	}
	if ast.IsBindingElement(declaration) {
		pattern := declaration.Parent
		variable := pattern.Parent
		if !ast.IsArrayBindingPattern(pattern) || len(pattern.Elements()) < 2 || pattern.Elements()[1] != declaration || !isConstDeclaration(variable) {
			return nil
		}
		loop := variable.Parent.Parent
		if ast.IsForOfStatement(loop) && loop.AsForInOrOfStatement().Initializer == variable.Parent {
			return &elementLoop{loop: loop, viaEntries: true}
		}
		return nil
	}
	if !isConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	loop := declaration.Parent.Parent
	if ast.IsForOfStatement(loop) && loop.AsForInOrOfStatement().Initializer == declaration.Parent {
		return &elementLoop{loop: loop, viaEntries: false}
	}
	return nil
}

// `unwrapExpression` keeps `list ?? []`, so strip an empty-array fallback here.
func withoutEmptyFallback(expression *ast.Node) *ast.Node {
	unwrapped := sharedmisc.UnwrapExpression(expression)
	if !ast.IsBinaryExpression(unwrapped) || unwrapped.AsBinaryExpression().OperatorToken.Kind != ast.KindQuestionQuestionToken {
		return unwrapped
	}
	binary := unwrapped.AsBinaryExpression()
	fallback := sharedmisc.UnwrapExpression(binary.Right)
	if ast.IsArrayLiteralExpression(fallback) && len(fallback.Elements()) == 0 {
		return sharedmisc.UnwrapExpression(binary.Left)
	}
	return unwrapped
}

// The list may be read as `list`, `list ?? []` or `list.entries()` / `list.values()`.
func iteratedList(loop *ast.Node, viaEntries bool) *ast.Node {
	source := withoutEmptyFallback(loop.AsForInOrOfStatement().Expression)
	if ast.IsCallExpression(source) &&
		len(source.Arguments()) == 0 &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(source.Expression())) {
		access := tsx.Unreparse(source.Expression())
		view := access.Name().Text()
		if !iterationViews[view] || (view == "entries") != viaEntries {
			return nil
		}
		source = sharedmisc.UnwrapExpression(tsx.Unreparse(access.Expression()))
	} else if viaEntries {
		return nil
	}
	if ast.IsIdentifier(source) {
		return source
	}
	return nil
}

func returnedDeclaration(callback *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil
	}
	body := callback.Body()
	if !ast.IsBlock(body) {
		return nil
	}
	var returns []*ast.Node
	hasNestedReturn := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			if tsx.Parent(node) == body && node.Expression() != nil {
				returns = append(returns, node.Expression())
			} else {
				hasNestedReturn = true
			}
			return
		}
		tsx.ForEachChild(node, visit)
	}
	for _, statement := range tsx.Statements(body) {
		visit(statement)
	}
	var returned *ast.Node
	if len(returns) > 0 {
		returned = sharedmisc.UnwrapExpression(returns[0])
	}
	if hasNestedReturn || len(returns) != 1 || returned == nil || !ast.IsIdentifier(returned) {
		return nil
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(returned, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if isConstDeclaration(declaration) && declaration.Parent.Parent.Parent == body {
		return declaration
	}
	return nil
}

func createsElement(declaration *ast.Node, typeChecker *checker.Checker) bool {
	allocation := sharedmisc.UnwrapExpression(declaration.Initializer())
	return allocation != nil &&
		ast.IsCallExpression(allocation) &&
		requestsql.IsGlobalMethodCall(allocation, "document", "createElement", typeChecker)
}

// The list is only ever iterated, so no element from elsewhere can be added to it.
func isOnlyIterated(list *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(declaration, ast.IsBlock)
	if scope == nil {
		return false
	}
	symbol := requestsql.ValueSymbol(list, typeChecker)
	references, _ := sharedmisc.IdentifiersByName(scope).Get(list.Text())
	for _, reference := range references {
		if reference == declaration.Name() || requestsql.ValueSymbol(reference, typeChecker) != symbol {
			continue
		}
		use := reference
		parent := tsx.Parent(use)
		if ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken &&
			parent.AsBinaryExpression().Left == use {
			use = parent
			parent = tsx.Parent(parent)
		} else if ast.IsPropertyAccessExpression(parent) &&
			tsx.Unreparse(parent.Expression()) == use &&
			ast.IsCallExpression(tsx.Parent(parent)) {
			if !iterationViews[parent.Name().Text()] {
				return false
			}
			use = tsx.Parent(parent)
			parent = tsx.Parent(use)
		}
		if !(ast.IsForOfStatement(parent) && tsx.Unreparse(parent.AsForInOrOfStatement().Expression) == use) {
			return false
		}
	}
	return true
}

// IsFreshMappedElement: each render maps its data to freshly created elements and gives each one a single
// listener. The elements never outlive the render that created them unless the caller keeps the returned
// wrapper.
func IsFreshMappedElement(receiver *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	var receiverDeclaration *ast.Node
	if symbol := requestsql.ValueSymbol(receiver, typeChecker); symbol != nil {
		receiverDeclaration = symbol.ValueDeclaration
	}
	element := loopOfElement(receiverDeclaration)
	if element == nil || requestsql.EnclosingLoop(call) != element.loop || requestsql.EnclosingLoop(element.loop) != nil {
		return false
	}
	list := iteratedList(element.loop, element.viaEntries)
	var declaration *ast.Node
	if list != nil {
		if symbol := requestsql.ValueSymbol(list, typeChecker); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	if list == nil || !isConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if tsx.FindAncestor(declaration, ast.IsFunctionLike) != tsx.FindAncestor(element.loop, ast.IsFunctionLike) {
		return false
	}
	mapping := sharedmisc.UnwrapExpression(declaration.Initializer())
	if mapping == nil || !ast.IsCallExpression(mapping) || len(mapping.Arguments()) != 1 {
		return false
	}
	method := sharedmisc.UnwrapExpression(tsx.Unreparse(mapping.Expression()))
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "map" {
		return false
	}
	if !typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(method.Expression())) {
		return false
	}
	created := returnedDeclaration(mapping.Arguments()[0], typeChecker)
	return created != nil && createsElement(created, typeChecker) && isOnlyIterated(list, declaration, typeChecker)
}
