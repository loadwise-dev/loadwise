// Port of lib/performance/request/fixed-emitter-loop.ts.
package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// isOnlyReadByLoop: the `const` array is only trusted when the loop is its sole reader, so no `push` or index write can
// change what it visits.
func isOnlyReadByLoop(declaration *ast.Node, loopList *ast.Node, typeChecker *checker.Checker) bool {
	symbol := ValueSymbol(loopList, typeChecker)
	otherReferences := 0
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node != declaration.Name() && node != loopList &&
			node.Text() == loopList.Text() && ValueSymbol(node, typeChecker) == symbol {
			otherReferences++
		}
		if otherReferences == 0 {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(ast.GetSourceFileOfNode(declaration).AsNode())
	return otherReferences == 0
}

// walkedLiteral: the array literal a `for...of` walks: written in place, or a `const` bound to one in the same file.
// Nil when undefined.
func walkedLiteral(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsArrayLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := ValueSymbol(value, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return nil
	}
	if !isOnlyReadByLoop(declaration, value, typeChecker) {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if ast.IsArrayLiteralExpression(initializer) {
		return initializer
	}
	return nil
}

// emitterNames: `child` or `['name', child]`: the emitter bindings one element names.
func emitterNames(element *ast.Node) []string {
	value := sharedmisc.UnwrapExpression(element)
	if ast.IsIdentifier(value) {
		return []string{value.Text()}
	}
	if !ast.IsArrayLiteralExpression(value) {
		return []string{}
	}
	names := []string{}
	for _, entry := range value.Elements() {
		inner := sharedmisc.UnwrapExpression(entry)
		if ast.IsIdentifier(inner) {
			names = append(names, inner.Text())
		}
	}
	return names
}

// hasDistinctEmitters: every element names an emitter binding of its own, so each emitter is visited once.
func hasDistinctEmitters(list *ast.Node) bool {
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) < 2 {
		return false
	}
	seen := map[string]bool{}
	for _, element := range list.Elements() {
		if ast.IsSpreadElement(element) {
			return false
		}
		names := emitterNames(element)
		if len(names) == 0 {
			return false
		}
		for _, name := range names {
			if seen[name] {
				return false
			}
		}
		for _, name := range names {
			seen[name] = true
		}
	}
	return true
}

// loopBindings returns nil when undefined.
func loopBindings(loop *ast.Node) *jskit.Set[string] {
	if !ast.IsForOfStatement(loop) || !ast.IsVariableDeclarationList(loop.Initializer()) {
		return nil
	}
	// A `let` binding can be reassigned inside the body, so the emitter is no longer the one the loop yields.
	if loop.Initializer().Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return nil
	}
	declarations := loop.Initializer().AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 0 {
		return nil
	}
	return coresyntaxast.BindingNames(declarations[0].Name(), nil)
}

// receiverBinding: only the loop binding itself: `child.bus` may be one emitter shared by several elements. Nil when
// undefined.
func receiverBinding(call *ast.Node) *ast.Node {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if ast.IsIdentifier(receiver) {
		return receiver
	}
	return nil
}

// IsFixedEmitterLoop: `for (const [name, child] of [['a', first], ['b', second]]) child.on(...)` at the top level of a
// file: the loop runs once and each distinct emitter gets one listener, the same as writing the calls out. A loop inside
// a function or another loop can run again, so it is not covered.
func IsFixedEmitterLoop(loop *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	bindings := loopBindings(loop)
	receiver := receiverBinding(call)
	if bindings == nil || receiver == nil || !bindings.Has(receiver.Text()) || !ast.IsForOfStatement(loop) {
		return false
	}
	if EnclosingLoop(loop) != nil || tsx.FindAncestor(loop, ast.IsFunctionLike) != nil {
		return false
	}
	list := walkedLiteral(loop.Expression(), typeChecker)
	return list != nil && hasDistinctEmitters(list)
}

// VisitsChildPipes: each spawn creates a new pair of output pipes. Keep loops over a shared child, duplicate pipes, and
// registrations on a different receiver visible.
func VisitsChildPipes(loop *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(loop) || !ast.IsVariableDeclarationList(loop.Initializer()) {
		return false
	}
	if loopBindings(loop) == nil || !ast.IsArrayLiteralExpression(loop.Expression()) {
		return false
	}
	bindingDeclarations := loop.Initializer().AsVariableDeclarationList().Declarations.Nodes
	var binding *ast.Node
	if len(bindingDeclarations) > 0 {
		binding = bindingDeclarations[0]
	}
	receiver := receiverBinding(call)
	if receiver == nil {
		return false
	}
	receiverSymbol := ValueSymbol(receiver, typeChecker)
	if receiverSymbol == nil || receiverSymbol.ValueDeclaration != binding {
		return false
	}
	pipes := loop.Expression().Elements()
	if len(pipes) != 2 {
		return false
	}
	first, second := pipes[0], pipes[1]
	if !ast.IsPropertyAccessExpression(first) || !ast.IsPropertyAccessExpression(second) {
		return false
	}
	if !ast.IsIdentifier(first.Expression()) || !ast.IsIdentifier(second.Expression()) {
		return false
	}
	firstName, secondName := first.Name().Text(), second.Name().Text()
	if firstName != "stderr" && secondName != "stderr" || firstName != "stdout" && secondName != "stdout" {
		return false
	}
	firstSymbol := ValueSymbol(first.Expression(), typeChecker)
	if firstSymbol == nil || firstSymbol.ValueDeclaration == nil {
		return false
	}
	child := firstSymbol.ValueDeclaration
	secondSymbol := ValueSymbol(second.Expression(), typeChecker)
	if secondSymbol == nil || secondSymbol.ValueDeclaration != child {
		return false
	}
	if !ast.IsVariableDeclaration(child) || tsx.Parent(tsx.Parent(tsx.Parent(child))) != tsx.Parent(loop) ||
		child.End() > loop.Pos() {
		return false
	}
	initializer := tsx.Unreparse(child.Initializer())
	if tsx.Parent(child).Flags&ast.NodeFlagsConst == 0 || initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	spawn := coresyntaxast.ResolveImportedBinding(initializer.Expression(), typeChecker, nil)
	return spawn != nil && spawn.Module == "child_process" && spawn.Exported != nil && *spawn.Exported == "spawn"
}
