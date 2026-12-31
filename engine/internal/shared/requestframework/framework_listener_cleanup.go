// Framework-specific cleanup that node-event-listener-leak accepts: a React Native subscription released
// with `.remove()`, and a target a Svelte or Solid hook creates and never lets escape.
package requestframework

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// lifecycleHooks is a membership set, never written after initialisation.
var lifecycleHooks = map[string]bool{"useEffect": true, "useLayoutEffect": true, "onMounted": true, "onBeforeMount": true}

// EnclosingHookCallback: React and Vue hooks by name; Svelte and Solid mount hooks through their import, and
// Svelte's `$effect` rune.
func EnclosingHookCallback(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := tsx.Parent(node)
	for current != nil {
		if (ast.IsArrowFunction(current) || ast.IsFunctionExpression(current)) &&
			tsx.Parent(current) != nil &&
			ast.IsCallExpression(tsx.Parent(current)) {
			hookCall := tsx.Parent(current)
			hookCallee := callsyntax.SkipOuterExpressions(hookCall.Expression())
			if isReactEffectMember(hookCallee, typeChecker) {
				return current
			}
			if ast.IsIdentifier(hookCallee) && lifecycleHooks[hookCallee.Text()] {
				return current
			}
			if frontendlifecycle.FrameworkMountHook(hookCall, typeChecker) != nil {
				return current
			}
			if _, isEffectRune := frontendlifecycle.SvelteEffectRune(hookCall, typeChecker); isEffectRune {
				return current
			}
		}
		current = tsx.Parent(current)
	}
	return nil
}

// isReactEffectMember reports whether the callee is `React.useEffect` or `React.useLayoutEffect`.
func isReactEffectMember(callee *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(callee) ||
		(callee.Name().Text() != "useEffect" && callee.Name().Text() != "useLayoutEffect") {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil)
	return binding != nil && binding.Module == "react"
}

func mountedRef(registration *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	callee := tsx.Unreparse(registration.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(tsx.Unreparse(callee.Expression())) {
		return nil
	}
	var alias *ast.Node
	if symbol := requestsql.ValueSymbol(tsx.Unreparse(callee.Expression()), typeChecker); symbol != nil {
		alias = symbol.ValueDeclaration
	}
	if alias == nil || !ast.IsVariableDeclaration(alias) || alias.Initializer() == nil || alias.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	if tsx.Parent(tsx.Parent(alias.Parent)) != tsx.Parent(tsx.Parent(registration)) || alias.End() > registration.Pos() {
		return nil
	}
	target := tsx.Unreparse(alias.Initializer())
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "value" || !ast.IsIdentifier(tsx.Unreparse(target.Expression())) {
		return nil
	}
	ref := requestsql.ValueSymbol(tsx.Unreparse(target.Expression()), typeChecker)
	var declaration *ast.Node
	if ref != nil {
		declaration = ref.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	initializer := tsx.Unreparse(declaration.Initializer())
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return nil
	}
	factory := coresyntaxast.ResolveImportedBinding(tsx.Unreparse(initializer.Expression()), typeChecker, nil)
	if factory != nil && factory.Module == "vue" && factory.Exported != nil && *factory.Exported == "ref" {
		return ref
	}
	return nil
}

// importedFromVue is `binding?.module === 'vue' && binding.exported === exported`.
func importedFromVue(binding *model.ModuleBinding, exported string) bool {
	return binding != nil && binding.Module == "vue" && binding.Exported != nil && *binding.Exported == exported
}

// RemovesVueRefListener: a ref can be cleared or rebound before unmount, so a match is only contextual evidence.
func RemovesVueRefListener(registration *ast.Node, hook *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(hook) || (hook.Modifiers() != nil && len(hook.Modifiers().Nodes) > 0) || tsx.Parent(tsx.Parent(registration)) != hook.Body() {
		return false
	}
	mount := tsx.Parent(hook)
	if !ast.IsCallExpression(mount) || !ast.IsExpressionStatement(tsx.Parent(mount)) {
		return false
	}
	scope := tsx.Parent(tsx.Parent(mount))
	if !ast.IsSourceFile(scope) && !ast.IsBlock(scope) {
		return false
	}
	origin := coresyntaxast.ResolveImportedBinding(tsx.Unreparse(mount.Expression()), typeChecker, nil)
	if !importedFromVue(origin, "onMounted") {
		return false
	}
	ref := mountedRef(registration, typeChecker)
	arguments := registration.Arguments()
	if ref == nil || len(arguments) < 2 || !ast.IsStringLiteralLike(arguments[0]) || !ast.IsIdentifier(arguments[1]) {
		return false
	}
	event, handler := arguments[0], arguments[1]
	listener := requestsql.ValueSymbol(handler, typeChecker)
	if listener == nil {
		return false
	}
	for _, statement := range tsx.Statements(scope) {
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(tsx.Unreparse(statement.Expression())) {
			continue
		}
		unmount := tsx.Unreparse(statement.Expression())
		imported := coresyntaxast.ResolveImportedBinding(tsx.Unreparse(unmount.Expression()), typeChecker, nil)
		if !importedFromVue(imported, "onUnmounted") {
			continue
		}
		unmountArguments := unmount.Arguments()
		if len(unmountArguments) == 0 {
			continue
		}
		callback := unmountArguments[0]
		if !ast.IsArrowFunction(callback) || !ast.IsBlock(callback.Body()) {
			continue
		}
		for _, line := range tsx.Statements(callback.Body()) {
			if !ast.IsExpressionStatement(line) || !ast.IsCallExpression(tsx.Unreparse(line.Expression())) {
				continue
			}
			removal := tsx.Unreparse(line.Expression())
			method := tsx.Unreparse(removal.Expression())
			if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "removeEventListener" {
				continue
			}
			receiver := tsx.Unreparse(method.Expression())
			if !ast.IsPropertyAccessExpression(receiver) ||
				receiver.Name().Text() != "value" ||
				!ast.IsIdentifier(tsx.Unreparse(receiver.Expression())) {
				continue
			}
			removalArguments := removal.Arguments()
			if len(removalArguments) >= 2 &&
				requestsql.ValueSymbol(tsx.Unreparse(receiver.Expression()), typeChecker) == ref &&
				ast.IsStringLiteralLike(removalArguments[0]) &&
				removalArguments[0].Text() == event.Text() &&
				ast.IsIdentifier(removalArguments[1]) &&
				requestsql.ValueSymbol(removalArguments[1], typeChecker) == listener &&
				frontendlifecycle.SameListenerCapture(registration, removal, typeChecker) {
				return true
			}
		}
	}
	return false
}

func isEventMap(registration *ast.Node, typeChecker *checker.Checker) bool {
	if len(registration.Arguments()) != 1 {
		return false
	}
	eventMap := registration.Arguments()[0]
	if ast.IsObjectLiteralExpression(eventMap) {
		return true
	}
	if !ast.IsIdentifier(eventMap) {
		return false
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(eventMap, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
		declaration.Initializer() != nil &&
		ast.IsObjectLiteralExpression(declaration.Initializer())
}

// UsesHookDisposer: some event buses return an unsubscribe function from on(). Node emitters
// normally return themselves, so a method name alone is insufficient evidence.
func UsesHookDisposer(registration *ast.Node, hook *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(hook) && !ast.IsFunctionExpression(hook) {
		return false
	}
	if !ast.IsCallExpression(tsx.Parent(hook)) || ast.HasSyntacticModifier(hook, ast.ModifierFlagsAsync) {
		return false
	}
	hookCall := tsx.Parent(hook)
	callee := tsx.Unreparse(hookCall.Expression())
	reactEffect := ast.IsIdentifier(callee) && (callee.Text() == "useEffect" || callee.Text() == "useLayoutEffect")
	if !reactEffect {
		mountHook := frontendlifecycle.FrameworkMountHook(hookCall, typeChecker)
		if mountHook == nil || mountHook.Framework != frontendlifecycle.MountFrameworkSvelte {
			return false
		}
	}
	body := hook.Body()
	var last *ast.Node
	var returned *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) > 0 {
			last = statements[len(statements)-1]
		}
		if last != nil && ast.IsReturnStatement(last) {
			returned = tsx.Unreparse(last.Expression())
		}
	} else {
		returned = body
	}
	if returned == nil {
		return false
	}
	result := typeChecker.GetTypeAtLocation(registration)
	callable := len(typeChecker.GetCallSignatures(result)) > 0
	if !callable && !coresyntaxast.HasBitMask(result.Flags(), checker.TypeFlagsAny, checker.TypeFlagsAny) {
		return false
	}
	if returned == registration {
		return callable || (!reactEffect && isEventMap(registration, typeChecker))
	}
	declaration := tsx.Parent(registration)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if !coresyntaxast.HasBitMask(declaration.Parent.Flags, ast.NodeFlagsConst, ast.NodeFlagsConst) ||
		tsx.Parent(tsx.Parent(declaration.Parent)) != body {
		return false
	}
	binding := requestsql.ValueSymbol(declaration.Name(), typeChecker)
	if binding == nil {
		return false
	}
	if requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		return ast.IsReturnStatement(node) && node != last && node.Pos() >= declaration.End()
	}, true) {
		return false
	}
	if ast.IsIdentifier(returned) {
		return callable && requestsql.ValueSymbol(returned, typeChecker) == binding
	}
	return callsDisposer(returned, binding, typeChecker)
}

func callsDisposer(returned *ast.Node, binding *ast.Symbol, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(returned) && !ast.IsFunctionExpression(returned) {
		return false
	}
	invokes := func(node *ast.Node) bool {
		return ast.IsCallExpression(node) &&
			len(node.Arguments()) == 0 &&
			ast.IsIdentifier(tsx.Unreparse(node.Expression())) &&
			requestsql.ValueSymbol(tsx.Unreparse(node.Expression()), typeChecker) == binding
	}
	if !ast.IsBlock(returned.Body()) {
		return invokes(returned.Body())
	}
	for _, statement := range tsx.Statements(returned.Body()) {
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		if invokes(tsx.Unreparse(statement.Expression())) {
			return true
		}
	}
	return false
}

// Some native bridges return a promise for the subscription handle.
func removesResolvedHandle(callback *ast.Node) bool {
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 1 {
		return false
	}
	handle := tsx.Parameters(callback)[0].Name()
	body := tsx.Unreparse(callback.Body())
	if !ast.IsIdentifier(handle) || !ast.IsCallExpression(body) || len(body.Arguments()) != 0 {
		return false
	}
	callee := tsx.Unreparse(body.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "remove" {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	return ast.IsIdentifier(receiver) && receiver.Text() == handle.Text()
}

// RemovesStoredSubscription recognizes subscription.remove() and subscription.then(handle => handle.remove()).
func RemovesStoredSubscription(registration *ast.Node, scope *ast.Node, typeChecker *checker.Checker) bool {
	declaration := tsx.Parent(registration)
	if ast.IsConditionalExpression(declaration) && declaration.AsConditionalExpression().Condition != registration {
		declaration = tsx.Parent(declaration)
	}
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	subscription := requestsql.ValueSymbol(declaration.Name(), typeChecker)
	if subscription == nil {
		return false
	}
	return slices.ContainsFunc(handleCalls(scope, typeChecker)[subscription], func(call *ast.Node) bool {
		arguments := call.Arguments()
		if callsyntax.SkipOuterExpressions(call.Expression()).Name().Text() == "remove" {
			return len(arguments) == 0
		}
		return declaration.Parent.Flags&ast.NodeFlagsConst != 0 && len(arguments) == 1 && removesResolvedHandle(tsx.Unreparse(arguments[0]))
	})
}

var handleCallsKey = rule.NewKey[map[*ast.Node]map[*ast.Symbol][]*ast.Node]("requestframework.handle-calls")

// handleCalls holds the `handle.remove()` and `handle.then(...)` calls of a scope by the handle, read once for all the
// registrations in it.
func handleCalls(scope *ast.Node, typeChecker *checker.Checker) map[*ast.Symbol][]*ast.Node {
	scopes := handleCallsKey.InChecker(typeChecker, func() map[*ast.Node]map[*ast.Symbol][]*ast.Node {
		return map[*ast.Node]map[*ast.Symbol][]*ast.Node{}
	})
	if known := scopes[scope]; known != nil {
		return known
	}
	calls := map[*ast.Symbol][]*ast.Node{}
	tsx.ForEachDescendant(scope, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := callsyntax.SkipOuterExpressions(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "remove" && callee.Name().Text() != "then" {
			return
		}
		if receiver := callsyntax.SkipOuterExpressions(callee.Expression()); ast.IsIdentifier(receiver) {
			handle := requestsql.ValueSymbol(receiver, typeChecker)
			calls[handle] = append(calls[handle], node)
		}
	})
	scopes[scope] = calls
	return calls
}

// IsNonEscapingLocalTarget: `const target = new EventTarget()` in a Svelte or Solid hook, used only through its
// own methods, becomes unreachable with its listeners when the hook returns, so nothing accumulates across
// mounts.
func IsNonEscapingLocalTarget(callee *ast.Node, hook *ast.Node, typeChecker *checker.Checker) bool {
	hookCall := tsx.Parent(hook)
	if !ast.IsCallExpression(hookCall) {
		return false
	}
	if frontendlifecycle.FrameworkMountHook(hookCall, typeChecker) == nil {
		if _, isEffectRune := frontendlifecycle.SvelteEffectRune(hookCall, typeChecker); !isEffectRune {
			return false
		}
	}
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	target := requestsql.ValueSymbol(receiver, typeChecker)
	var declaration *ast.Node
	if target != nil {
		declaration = target.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Initializer() == nil ||
		!ast.IsNewExpression(callsyntax.SkipOuterExpressions(declaration.Initializer())) ||
		!coresyntaxast.HasBitMask(declaration.Parent.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) ||
		tsx.FindAncestor(declaration, ast.IsFunctionLike) != hook {
		return false
	}
	return !requestsql.ContainsMatchingNode(hook, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || node == declaration.Name() || requestsql.ValueSymbol(node, typeChecker) != target {
			return false
		}
		access := tsx.Parent(node)
		if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != node {
			return true
		}
		return !ast.IsCallExpression(tsx.Parent(access)) || tsx.Unreparse(tsx.Parent(access).Expression()) != access
	}, false)
}
