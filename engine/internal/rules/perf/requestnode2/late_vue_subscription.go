package requestnode2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Vue does not wait for an async mount hook before running unmount cleanup.
// A disposer assigned after suspension can therefore miss its only caller.
func lateVueSubscription(site listenerSite, context *rule.Context) bool {
	hook := site.hook
	if hook == nil || site.loop != nil || !coresyntaxast.IsAsyncFunction(hook) || !ast.IsArrowFunction(hook) ||
		!ast.IsBlock(hook.Body()) || site.callee.Name().Text() != "on" {
		return false
	}
	args := tsx.Arguments(site.call)
	if len(args) != 2 || !ast.IsStringLiteral(args[0]) || !ast.IsArrowFunction(args[1]) {
		return false
	}
	assignment := tsx.Parent(site.call)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		assignment.AsBinaryExpression().Right != site.call || !ast.IsIdentifier(assignment.AsBinaryExpression().Left) {
		return false
	}
	target := assignment.AsBinaryExpression().Left
	component, ok := sharedmisc.ComponentOfScript(context.FileName())
	scope := vueHookScope(hook, "onMounted", context.Checker)
	return ok && scope == context.File.AsNode() && suspendedBeforeRegistration(hook.Body(), assignment, context.Checker) &&
		importedEventBus(site.callee.Expression(), context.Checker) &&
		onlyDisposedAtUnmount(target, scope, context.Checker) &&
		sharedmisc.OnlyInVueSetup(context.FS(), component, target.Text())
}

func vueHookScope(callback *ast.Node, hook string, typeChecker *checker.Checker) *ast.Node {
	call := tsx.Parent(callback)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || tsx.Arguments(call)[0] != callback ||
		!ast.IsExpressionStatement(tsx.Parent(call)) {
		return nil
	}
	name, imported := collections.ImportedName(call.Expression(), typeChecker, []string{"vue"})
	scope := tsx.Parent(tsx.Parent(call))
	if !imported || name != hook || !ast.IsSourceFile(scope) {
		return nil
	}
	return scope
}

// Require a direct await of an async function that can itself suspend. A
// conditional return after the await may be the component's cancellation guard.
func suspendedBeforeRegistration(body, assignment *ast.Node, typeChecker *checker.Checker) bool {
	steps := tsx.Statements(body)
	if len(steps) < 2 || !ast.IsExpressionStatement(steps[len(steps)-1]) || steps[len(steps)-1].Expression() != assignment {
		return false
	}
	for index := len(steps) - 2; index >= 0; index-- {
		step := steps[index]
		if ast.IsExpressionStatement(step) && ast.IsAwaitExpression(step.Expression()) {
			call := step.Expression().Expression()
			if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) {
				return false
			}
			helper := listenerValueDeclaration(call.Expression(), typeChecker)
			return helper != nil && ast.IsFunctionDeclaration(helper) && helper.Body() != nil &&
				coresyntaxast.IsAsyncFunction(helper) && hasAwaitedCall(helper.Body())
		}
		if !ast.IsIfStatement(step) || step.AsIfStatement().ElseStatement != nil {
			return false
		}
		branch := step.AsIfStatement().ThenStatement
		if !ast.IsBlock(branch) || len(tsx.Statements(branch)) != 1 {
			return false
		}
		action := tsx.Statements(branch)[0]
		// A never-returning helper can abort registration on cancellation.
		if !ast.IsExpressionStatement(action) || !ast.IsCallExpression(action.Expression()) ||
			typeChecker.GetTypeAtLocation(action.Expression()).Flags()&checker.TypeFlagsVoid == 0 {
			return false
		}
	}
	return false
}

func hasAwaitedCall(body *ast.Node) bool {
	for _, statement := range tsx.Statements(body) {
		if ast.IsExpressionStatement(statement) && ast.IsAwaitExpression(statement.Expression()) &&
			ast.IsCallExpression(statement.Expression().Expression()) {
			return true
		}
	}
	return false
}

// The bus is imported, and this component only emits on it or registers the
// listener. An alias, reset, or another way of removing listeners is opaque.
func importedEventBus(receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) != 1 || !ast.IsImportSpecifier(symbol.Declarations[0]) {
		return false
	}
	file := ast.GetSourceFileOfNode(receiver)
	for _, use := range coresyntaxast.ReferencesOf(symbol.Declarations[0].Name(), file.AsNode(), typeChecker) {
		if use == receiver {
			continue
		}
		access := tsx.Parent(use)
		if !ast.IsPropertyAccessExpression(access) || access.Expression() != use || access.Name().Text() != "emit" ||
			!ast.IsCallExpression(tsx.Parent(access)) || tsx.Parent(access).Expression() != access {
			return false
		}
	}
	return true
}

func onlyDisposedAtUnmount(target, scope *ast.Node, typeChecker *checker.Checker) bool {
	handle := listenerValueDeclaration(target, typeChecker)
	if handle == nil || !ast.IsVariableDeclaration(handle) || handle.Initializer() != nil ||
		!ast.IsIdentifier(handle.Name()) || tsx.Parent(tsx.Parent(tsx.Parent(handle))) != scope {
		return false
	}
	annotation := tsx.DeclaredType(handle)
	if annotation == nil || annotation.Kind != ast.KindFunctionType {
		return false
	}
	uses := coresyntaxast.ReferencesOf(handle.Name(), scope, typeChecker)
	if len(uses) != 3 || uses[0] != target || !ast.IsIfStatement(tsx.Parent(uses[1])) {
		return false
	}
	guard := tsx.Parent(uses[1])
	branch := guard.AsIfStatement().ThenStatement
	if guard.Expression() != uses[1] || !ast.IsBlock(branch) || len(tsx.Statements(branch)) != 1 {
		return false
	}
	step := tsx.Statements(branch)[0]
	if !ast.IsExpressionStatement(step) || !ast.IsCallExpression(step.Expression()) ||
		step.Expression().Expression() != uses[2] || len(tsx.Arguments(step.Expression())) != 0 {
		return false
	}
	unmount := tsx.Parent(tsx.Parent(guard))
	if !ast.IsArrowFunction(unmount) || coresyntaxast.IsAsyncFunction(unmount) ||
		vueHookScope(unmount, "onUnmounted", typeChecker) != scope {
		return false
	}
	// Teardown may set a cancellation flag read by the resumed mount hook.
	writes := collections.WrittenBindings(unmount.Body(), typeChecker)
	return writes.Reassigned.Len() == 0 && writes.Mutated.Len() == 0
}
