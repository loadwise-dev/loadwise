// Port of lib/performance/request/node-event-listener-leak.ts.
package requestnode2

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/frontendlifecycle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestframework"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func hasOnceOrSignalOption(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 3 {
		return false
	}
	expr := ast.SkipOuterExpressions(arguments[2], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(expr) {
		return false
	}
	for _, prop := range expr.Properties() {
		name, _ := perfanalysis.PropertyName(prop)
		if name == "signal" || name == "once" && ast.IsPropertyAssignment(prop) && tsx.Unreparse(prop.Initializer()).Kind == ast.KindTrueKeyword {
			return true
		}
	}
	return false
}

func isEventRemoveMethod(method string) bool {
	return method == "off" || method == "removeListener" || method == "removeEventListener" || method == "removeAllListeners"
}

// Outside a lifecycle hook any removal by handler counts, but removeAllListeners must always clear the
// registration's own emitter, since it takes no handler to match.
func hasListenerCleanup(scope, registration *ast.Node, matchesHandler bool, typeChecker *checker.Checker) bool {
	return requestsql.ContainsMatchingNode(scope, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := tsx.Unreparse(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		method := callee.Name().Text()
		if method == "removeAllListeners" {
			return removesAllListeners(node, registration, typeChecker)
		}
		return isEventRemoveMethod(method) && (!matchesHandler || matchesCleanupTarget(node, registration, scope, typeChecker))
	}, false)
}

func listenerText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

func isSameEvent(cleanEvent, regEvent *ast.Node) bool {
	cleanupEvent := ast.SkipOuterExpressions(cleanEvent, ast.OEKAll)
	registrationEvent := ast.SkipOuterExpressions(regEvent, ast.OEKAll)
	if ast.IsStringLiteralLike(cleanupEvent) && ast.IsStringLiteralLike(registrationEvent) {
		return cleanupEvent.Text() == registrationEvent.Text()
	}
	return listenerText(cleanupEvent) == listenerText(registrationEvent)
}

const maxAliasHops = 3

func listenerValueDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if symbol := requestsql.ValueSymbol(identifier, typeChecker); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}

// ResolveConstAlias follows const alias = value a few steps, so const bus = emitter and emitter compare as one emitter.
func ResolveConstAlias(expression *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for hop := 0; hop < maxAliasHops && ast.IsIdentifier(current); hop++ {
		declaration := listenerValueDeclaration(current, checkerAdapter)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			break
		}
		if tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
			break
		}
		current = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	}
	return current
}

func isSameEmitter(cleanup, registration *ast.Node, typeChecker *checker.Checker) bool {
	cleanupCallee := ast.SkipOuterExpressions(cleanup.Expression(), ast.OEKAll)
	registrationCallee := ast.SkipOuterExpressions(registration.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(cleanupCallee) || !ast.IsPropertyAccessExpression(registrationCallee) {
		return false
	}
	cleanupReceiver := ast.SkipOuterExpressions(cleanupCallee.Expression(), ast.OEKAll)
	registrationReceiver := ast.SkipOuterExpressions(registrationCallee.Expression(), ast.OEKAll)
	return listenerText(cleanupReceiver) == listenerText(registrationReceiver) ||
		listenerText(ResolveConstAlias(cleanupReceiver, typeChecker)) == listenerText(ResolveConstAlias(registrationReceiver, typeChecker))
}

// emitter.removeAllListeners() clears every event, emitter.removeAllListeners(event) only that one.
func removesAllListeners(cleanupCall, registration *ast.Node, typeChecker *checker.Checker) bool {
	if !isSameEmitter(cleanupCall, registration, typeChecker) {
		return false
	}
	cleanArgs, regArgs := tsx.Arguments(cleanupCall), tsx.Arguments(registration)
	if len(cleanArgs) == 0 {
		return true
	}
	if len(regArgs) == 0 {
		return false
	}
	cleanEvent, regEvent := cleanArgs[0], regArgs[0]
	return isSameEvent(cleanEvent, regEvent) || isSameEvent(ResolveConstAlias(cleanEvent, typeChecker), ResolveConstAlias(regEvent, typeChecker))
}

func matchesCleanupTarget(cleanupCall, registration, hook *ast.Node, typeChecker *checker.Checker) bool {
	cleanCallee := ast.SkipOuterExpressions(cleanupCall.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(cleanCallee) || !isEventRemoveMethod(cleanCallee.Name().Text()) {
		return false
	}
	regCallee := ast.SkipOuterExpressions(registration.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(regCallee) {
		return false
	}
	cleanupReceiver := ast.SkipOuterExpressions(cleanCallee.Expression(), ast.OEKAll)
	regReceiver := ast.SkipOuterExpressions(regCallee.Expression(), ast.OEKAll)
	if listenerText(cleanupReceiver) != listenerText(regReceiver) {
		if hook == nil || typeChecker == nil || !requestsql.IsStoredReceiverAlias(cleanupReceiver, regReceiver, registration, hook, typeChecker) {
			return false
		}
	}
	cleanArgs, regArgs := tsx.Arguments(cleanupCall), tsx.Arguments(registration)
	if len(cleanArgs) == 0 || len(regArgs) == 0 || !isSameEvent(cleanArgs[0], regArgs[0]) {
		return false
	}
	if len(cleanArgs) < 2 || len(regArgs) < 2 {
		return false
	}
	cleanupHandler := ast.SkipOuterExpressions(cleanArgs[1], ast.OEKAll)
	registrationHandler := ast.SkipOuterExpressions(regArgs[1], ast.OEKAll)
	if ast.IsArrowFunction(registrationHandler) || ast.IsFunctionExpression(registrationHandler) {
		return false
	}
	// this.onData.bind(this) makes a new function on every call, so matching text removes nothing.
	if isBindCall(registrationHandler) {
		return false
	}
	return listenerText(cleanupHandler) == listenerText(registrationHandler)
}

func isBindCall(expression *ast.Node) bool {
	if !ast.IsCallExpression(expression) {
		return false
	}
	callee := tsx.Unreparse(expression.Expression())
	return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "bind"
}

func hasUnmountCleanup(enclosingFn, registration, hook *ast.Node, typeChecker *checker.Checker) bool {
	return requestsql.ContainsMatchingNode(enclosingFn, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
		isUnmountHook := ast.IsIdentifier(callee) && (callee.Text() == "onBeforeUnmount" || callee.Text() == "onUnmounted") || frontendlifecycle.IsFrameworkUnmountHook(node, typeChecker)
		if !isUnmountHook {
			return false
		}
		arguments := tsx.Arguments(node)
		return len(arguments) > 0 && requestsql.ContainsMatchingNode(tsx.Unreparse(arguments[0]), func(inner *ast.Node) bool {
			return ast.IsCallExpression(inner) && matchesCleanupTarget(inner, registration, hook, typeChecker)
		}, false)
	}, false)
}

func isLiteralList(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	if value == nil || !ast.IsArrayLiteralExpression(value) {
		return false
	}
	for _, rawElement := range value.Elements() {
		element := tsx.Unreparse(rawElement)
		if !ast.IsStringLiteralLike(element) && !ast.IsNumericLiteral(element) {
			return false
		}
	}
	return true
}

// ['a', 'b'].flatMap((name) => [name + '.hot', name + '.cold']): computed once from literals, so it is as
// fixed as the literal list it starts from.
func isDerivedLiteralList(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	if value == nil || isLiteralList(value) {
		return value != nil
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := tsx.Unreparse(value.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	name := callee.Name().Text()
	arguments := tsx.Arguments(value)
	return (name == "map" || name == "flatMap" || name == "filter") && len(arguments) == 1 &&
		ast.IsArrowFunction(tsx.Unreparse(arguments[0])) && isDerivedLiteralList(callee.Expression())
}

// Array callbacks can receive the collection itself. Keep the finding if we cannot rule out that escape.
func readsListByIteration(call *ast.Node) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !requestsql.ARRAY_LOOP_METHODS[callee.Name().Text()] {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || !ast.IsArrowFunction(tsx.Unreparse(arguments[0])) {
		return false
	}
	listParameterIndex := 2
	if callee.Name().Text() == "reduce" {
		listParameterIndex = 3
	}
	parameters := tsx.Parameters(tsx.Unreparse(arguments[0]))
	if len(parameters) > listParameterIndex {
		return false
	}
	for _, parameter := range parameters {
		if parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
	}
	return true
}

func isIterationUse(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	target := reference
	if ast.IsPropertyAccessExpression(parent) && parent.Name() == reference {
		target = parent
	}
	container := tsx.Parent(target)
	if ast.IsForOfStatement(container) {
		return tsx.Unreparse(container.Expression()) == target
	}
	if !ast.IsPropertyAccessExpression(container) || tsx.Unreparse(container.Expression()) != target {
		return false
	}
	call := tsx.Parent(container)
	return ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == container && readsListByIteration(call)
}

// Require an explicit module marker before treating a top-level binding as file-local.
func hasModuleSyntax(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) ||
			ast.IsImportEqualsDeclaration(statement) && ast.IsExternalModuleReference(statement.AsImportEqualsDeclaration().ModuleReference) ||
			ast.IsExportDeclaration(statement) || ast.IsExportAssignment(statement) ||
			ast.CanHaveModifiers(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
			return true
		}
	}
	return false
}

func isStaticReadonlyList(declaration *ast.Node) bool {
	return ast.IsPropertyDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) &&
		ast.HasSyntacticModifier(declaration, ast.ModifierFlagsStatic) && ast.HasSyntacticModifier(declaration, ast.ModifierFlagsReadonly)
}

func isConstantList(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if isLiteralList(value) {
		return true
	}
	if value == nil {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(value)
	var symbol *ast.Symbol
	var declaredName *ast.Node
	if ast.IsIdentifier(value) {
		symbol = requestsql.ValueSymbol(value, typeChecker)
		if symbol == nil || len(symbol.Declarations) == 0 {
			return false
		}
		declaration := symbol.Declarations[0]
		if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return false
		}
		list := tsx.Parent(declaration)
		if list.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
			return false
		}
		statement := tsx.Parent(list)
		if tsx.Parent(statement) == sourceFile.AsNode() && !hasModuleSyntax(sourceFile) {
			return false
		}
		if ast.GetSourceFileOfNode(declaration) != sourceFile || !isDerivedLiteralList(declaration.Initializer()) {
			return false
		}
		if ast.IsVariableStatement(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
			return false
		}
		declaredName = declaration.Name()
	} else if ast.IsPropertyAccessExpression(value) && ast.IsIdentifier(value.Name()) &&
		(tsx.Unreparse(value.Expression()).Kind == ast.KindThisKeyword || ast.IsIdentifier(tsx.Unreparse(value.Expression()))) {
		symbol = requestsql.ValueSymbol(value.Name(), typeChecker)
		if symbol == nil || len(symbol.Declarations) == 0 {
			return false
		}
		declaration := symbol.Declarations[0]
		if !isStaticReadonlyList(declaration) || ast.GetSourceFileOfNode(declaration) != sourceFile || !isLiteralList(declaration.Initializer()) {
			return false
		}
		declaredName = declaration.Name()
	} else {
		return false
	}

	return !requestsql.ContainsMatchingNode(sourceFile.AsNode(), func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && node.Text() == declaredName.Text() && node != declaredName &&
			(requestsql.ValueSymbol(node, typeChecker) == symbol || ast.IsExportSpecifier(tsx.Parent(node))) && !isIterationUse(node)
	}, false)
}

func iteratesConstantList(loop *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsForOfStatement(loop) {
		return isConstantList(loop.Expression(), typeChecker)
	}
	if !ast.IsCallExpression(loop) {
		return false
	}
	callee := tsx.Unreparse(loop.Expression())
	return ast.IsPropertyAccessExpression(callee) && readsListByIteration(loop) && isConstantList(callee.Expression(), typeChecker)
}

func repeatingLoop(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	loop := requestsql.EnclosingLoop(node)
	for loop != nil && iteratesConstantList(loop, typeChecker) {
		loop = requestsql.EnclosingLoop(loop)
	}
	return loop
}

func isFreshReceiver(callee, call, hook, handler *ast.Node, typeChecker *checker.Checker) bool {
	receiver := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	if callee.Name().Text() == "addEventListener" && hook == nil && requestframework.IsFreshMappedElement(receiver, call, typeChecker) {
		return true
	}
	declaration := listenerValueDeclaration(receiver, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsVariableStatement(tsx.Parent(tsx.Parent(declaration))) {
		return false
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	allocation := sharedmisc.UnwrapExpression(declaration.Initializer())
	if allocation == nil || !ast.IsCallExpression(allocation) {
		return false
	}
	loop := requestsql.EnclosingLoop(call)
	if callee.Name().Text() == "addEventListener" {
		return hook == nil && loop != nil && requestsql.EnclosingLoop(declaration) == loop &&
			requestsql.IsGlobalMethodCall(allocation, "document", "createElement", typeChecker)
	}
	binding := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(allocation.Expression()), typeChecker, &coresyntaxast.ImportBindingOptions{
		IncludeNamespaceImports: new(false),
	})
	if binding == nil || binding.Exported == nil {
		return false
	}
	if binding.Module == "fs" && *binding.Exported == "createReadStream" {
		return loop == nil && hook == nil && handler != nil && requestframework.IsRequestOwnedReadStream(call, declaration, receiver, handler, typeChecker)
	}
	// Watch mode creates each watcher for the matching configuration's lifetime.
	if binding.Module == "rollup" && *binding.Exported == "watch" {
		return hook == nil && handler == nil && loop != nil && requestsql.EnclosingLoop(declaration) == loop
	}
	// A multipart parser allocated by the request callback handles a single request.
	return binding.Module == "busboy" && (*binding.Exported == "default" || *binding.Exported == "*") &&
		loop == nil && hook == nil && handler != nil && tsx.FindAncestor(call, ast.IsFunctionLike) == handler &&
		tsx.FindAncestor(declaration, ast.IsFunctionLike) == handler
}

// Whether expression reads a binding declared inside loop, such as the loop variable, so a call like
// open(id) can return a different emitter each iteration. getSharedBus() cannot show that.
func readsIterationBinding(expression, loop *ast.Node, typeChecker *checker.Checker) bool {
	return requestsql.ContainsMatchingNode(expression, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) {
			return false
		}
		declaration := listenerValueDeclaration(node, typeChecker)
		return declaration != nil && ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(loop) &&
			declaration.Pos() >= loop.Pos() && declaration.End() <= loop.End()
	}, true)
}

// close, end and finish fire once and retire the emitter, so a listener for one on an emitter this
// iteration obtained for itself goes away with that emitter. Only a constructor or a call fed by the
// iteration shows the emitter is the iteration's own rather than one shared instance.
func isTerminalListenerOnLoopLocal(callee, call, loop, hook *ast.Node, typeChecker *checker.Checker) bool {
	receiver := tsx.Unreparse(callee.Expression())
	arguments := tsx.Arguments(call)
	if loop == nil || hook != nil || !ast.IsIdentifier(receiver) || len(arguments) == 0 {
		return false
	}
	event := tsx.Unreparse(arguments[0])
	if !ast.IsStringLiteralLike(event) || event.Text() != "close" && event.Text() != "end" && event.Text() != "finish" {
		return false
	}
	declaration := listenerValueDeclaration(receiver, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	if requestsql.EnclosingLoop(declaration) != loop {
		return false
	}
	allocatedCall := sharedmisc.UnwrapExpression(declaration.Initializer())
	if allocatedCall != nil && ast.IsAwaitExpression(allocatedCall) {
		allocatedCall = sharedmisc.UnwrapExpression(allocatedCall.Expression())
	}
	if allocatedCall == nil {
		return false
	}
	if ast.IsNewExpression(allocatedCall) {
		return true
	}
	if !ast.IsCallExpression(allocatedCall) {
		return false
	}
	for _, argument := range tsx.Arguments(allocatedCall) {
		if readsIterationBinding(tsx.Unreparse(argument), loop, typeChecker) {
			return true
		}
	}
	return false
}

func isStatic(node *ast.Node) bool {
	return ast.CanHaveModifiers(node) && ast.HasSyntacticModifier(node, ast.ModifierFlagsStatic)
}

// The class member whose body supplies this; arrow functions keep the outer this, other functions rebind it.
func thisClassMember(receiver *ast.Node) (owner, member *ast.Node) {
	member = tsx.FindAncestor(tsx.Parent(receiver), func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) && !ast.IsArrowFunction(node)
	})
	if member == nil || !(ast.IsMethodDeclaration(member) || ast.IsConstructorDeclaration(member) ||
		ast.IsGetAccessorDeclaration(member) || ast.IsSetAccessorDeclaration(member)) || !ast.IsClassLike(tsx.Parent(member)) {
		return nil, nil
	}
	return tsx.Parent(member), member
}

// this.addListener(...) in a class with no base class that implements that method itself calls the
// class's own registry API, not an EventEmitter or DOM target.
func callsOwnRegistryMethod(callee *ast.Node) bool {
	receiver := tsx.Unreparse(callee.Expression())
	if receiver.Kind != ast.KindThisKeyword {
		return false
	}
	owner, member := thisClassMember(receiver)
	if owner == nil {
		return false
	}
	if clauses := owner.ClassLikeData().HeritageClauses; clauses != nil {
		for _, clause := range clauses.Nodes {
			if clause.AsHeritageClause().Token == ast.KindExtendsKeyword {
				return false
			}
		}
	}
	for _, declaration := range owner.Members() {
		if !ast.IsMethodDeclaration(declaration) || declaration.Body() == nil {
			continue
		}
		name, ok := perfanalysis.PropertyName(declaration)
		if ok && name == callee.Name().Text() && isStatic(declaration) == isStatic(member) {
			return true
		}
	}
	return false
}

func isBoundedLoopRegistration(call, callee, loop *ast.Node, typeChecker *checker.Checker) bool {
	return requestsql.IsBulkListenerRegistration(call, loop, typeChecker) ||
		requestsql.IsFixedEmitterLoop(loop, call, typeChecker) ||
		callee.Name().Text() != "addEventListener" && requestframework.IsFreshLoopSocket(tsx.Unreparse(callee.Expression()), call, loop, typeChecker)
}

// A class registers in one method and removes the same event and handler in another (init and reset).
func isRemovedByOtherClassMember(call *ast.Node, typeChecker *checker.Checker) bool {
	owner, currentMember := thisClassMember(call)
	if owner == nil {
		return false
	}
	for _, member := range owner.Members() {
		if member != currentMember && ast.IsMethodDeclaration(member) && member.Body() != nil &&
			hasListenerCleanup(member.Body(), call, true, typeChecker) {
			return true
		}
	}
	return false
}

func isRequestScopedEmitter(callee *ast.Node) bool {
	receiver := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	switch receiver.Text() {
	case "req", "_req", "request", "_request", "res", "_res", "response", "_response", "reply", "_reply", "socket", "stream":
		return true
	}
	return false
}

// useEffect(() => { ... }, []) with no cleanup of any kind: the callback runs once when the component mounts.
// A cleanup that fails to remove this listener is a different bug and stays firm.
func runsOncePerMount(hook *ast.Node) bool {
	effect := tsx.Parent(hook)
	if requestsql.ContainsMatchingNode(hook, func(node *ast.Node) bool {
		return ast.IsReturnStatement(node) && node.Expression() != nil
	}, true) {
		return false
	}
	if !ast.IsCallExpression(effect) {
		return false
	}
	arguments := tsx.Arguments(effect)
	if len(arguments) != 2 || tsx.Unreparse(arguments[0]) != hook {
		return false
	}
	callee := ast.SkipOuterExpressions(effect.Expression(), ast.OEKAll)
	name := ""
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name().Text()
	} else if ast.IsIdentifier(callee) {
		name = callee.Text()
	}
	dependencies := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
	return (name == "useEffect" || name == "useLayoutEffect") && ast.IsArrayLiteralExpression(dependencies) && len(dependencies.Elements()) == 0
}

type listenerSite struct {
	call, callee, hook, loop, handler *ast.Node
}

func isHandlerOnlyLocalEmitter(site listenerSite, typeChecker *checker.Checker) bool {
	if site.loop != nil || site.hook != nil || site.handler == nil {
		return false
	}
	return requestframework.IsRequestOwnedStreamCall(site.callee, site.call, site.handler, typeChecker) ||
		requestframework.IsRequestLocalEmitter(site.callee, site.handler, typeChecker)
}

// Registrations whose target is bounded, freshly created or owned by the request, so it goes away with it.
func isSelfContainedTarget(site listenerSite, typeChecker *checker.Checker) bool {
	if site.loop != nil && site.hook == nil && site.handler == nil && isBoundedLoopRegistration(site.call, site.callee, site.loop, typeChecker) {
		return true
	}
	if isFreshReceiver(site.callee, site.call, site.hook, site.handler, typeChecker) {
		return true
	}
	if isHandlerOnlyLocalEmitter(site, typeChecker) {
		return true
	}
	if callsOwnRegistryMethod(site.callee) {
		return true
	}
	if isTerminalListenerOnLoopLocal(site.callee, site.call, site.loop, site.hook, typeChecker) {
		return true
	}
	return site.handler != nil && site.loop == nil && site.hook == nil && isRequestScopedEmitter(site.callee)
}

func hasHookCleanup(site listenerSite, typeChecker *checker.Checker) bool {
	if site.hook == nil {
		return false
	}
	if requestframework.IsNonEscapingLocalTarget(site.callee, site.hook, typeChecker) {
		return true
	}
	if requestsql.HasEffectDestroyedFreshNodeCleanup(site.hook, site.callee, site.loop, typeChecker) {
		return true
	}
	enclosingFn := tsx.FindAncestor(tsx.Parent(site.hook), ast.IsFunctionLike)
	return enclosingFn != nil && hasUnmountCleanup(enclosingFn, site.call, site.hook, typeChecker)
}

func hasRegistrationCleanup(site listenerSite, typeChecker *checker.Checker) bool {
	cleanupScope := site.hook
	if cleanupScope == nil {
		cleanupScope = tsx.FindAncestor(site.call, ast.IsFunctionLike)
	}
	if cleanupScope != nil && hasListenerCleanup(cleanupScope, site.call, site.hook != nil, typeChecker) {
		return true
	}
	if site.hook == nil && isRemovedByOtherClassMember(site.call, typeChecker) {
		return true
	}
	if cleanupScope != nil && requestframework.RemovesStoredSubscription(site.call, cleanupScope, typeChecker) {
		return true
	}
	return hasHookCleanup(site, typeChecker)
}

func hookReviewReason(site listenerSite, hook *ast.Node, typeChecker *checker.Checker) string {
	if site.loop == nil && site.callee.Name().Text() == "on" && requestframework.UsesHookDisposer(site.call, hook, typeChecker) {
		return "The hook uses the subscription result for cleanup. Verify that it unsubscribes this listener."
	}
	if site.loop == nil && site.callee.Name().Text() == "addEventListener" && requestframework.RemovesVueRefListener(site.call, hook, typeChecker) {
		return "The unmount hook removes the listener through the same ref. Check that it still points at the mounted target."
	}
	if runsOncePerMount(hook) {
		return "This effect has an empty dependency array, so it registers once per mount. It only accumulates if the component is remounted; verify that it stays mounted."
	}
	return ""
}

func leakReviewReason(site listenerSite, typeChecker *checker.Checker) string {
	if site.hook != nil {
		return hookReviewReason(site, site.hook, typeChecker)
	}
	if site.loop != nil && requestsql.VisitsChildPipes(site.loop, site.call, typeChecker) {
		return "This loop visits each output pipe of a newly spawned child once. Verify that the pipes remain distinct."
	}
	return ""
}

func checkNodeEventListenerLeak(call *ast.Node, context *rule.Context) {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	method := callee.Name().Text()
	if method != "on" && method != "addListener" && method != "addEventListener" {
		return
	}
	if method == "addEventListener" && hasOnceOrSignalOption(call) {
		return
	}
	site := listenerSite{
		call:    call,
		callee:  callee,
		hook:    requestframework.EnclosingHookCallback(call, context.Checker),
		loop:    repeatingLoop(call, context.Checker),
		handler: requestsources.EnclosingRequestHandler(call),
	}
	if site.hook == nil && site.loop == nil && site.handler == nil {
		return
	}
	if isSelfContainedTarget(site, context.Checker) || hasRegistrationCleanup(site, context.Checker) {
		return
	}
	context.Report(call, "node-event-listener-leak",
		"Event listener registered inside a repeated or per-request context without matching cleanup leaks listeners over time.",
		leakReviewReason(site, context.Checker), nil)
}
