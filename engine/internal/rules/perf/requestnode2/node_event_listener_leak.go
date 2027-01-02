package requestnode2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestframework"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func hasOnceOrSignalOption(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 3 {
		return false
	}
	options := frontendlifecycle.ListenerOptions(arguments[2], typeChecker)
	return ast.IsObjectLiteralExpression(options) && frontendlifecycle.ListenerMayRelease(options, typeChecker)
}

func isEventRemoveMethod(method string) bool {
	return method == "off" || method == "removeListener" || method == "removeEventListener" || method == "removeAllListeners"
}

// listenerRemovals holds the calls that remove listeners: those anywhere in a scope, and those in the unmount hooks of a
// component. A scope with many registrations reads them once.
type listenerRemovals struct {
	inScope   map[*ast.Node][]*ast.Node
	inUnmount map[*ast.Node][]*ast.Node
	// returnsValue tells whether a hook returns anything, which a cleanup needs.
	returnsValue map[*ast.Node]bool
}

var listenerRemovalsKey = rule.NewKey[*listenerRemovals]("requestnode2.listener-removals")

func listenerRemovalsOf(typeChecker *checker.Checker) *listenerRemovals {
	return listenerRemovalsKey.InChecker(typeChecker, func() *listenerRemovals {
		return &listenerRemovals{inScope: map[*ast.Node][]*ast.Node{}, inUnmount: map[*ast.Node][]*ast.Node{}, returnsValue: map[*ast.Node]bool{}}
	})
}

func removalCalls(scope *ast.Node) []*ast.Node {
	var calls []*ast.Node
	tsx.ForEachDescendant(scope, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
		if ast.IsPropertyAccessExpression(callee) && isEventRemoveMethod(callee.Name().Text()) {
			calls = append(calls, node)
		}
	})
	return calls
}

func hasListenerCleanup(scope, registration *ast.Node, typeChecker *checker.Checker) bool {
	removals := listenerRemovalsOf(typeChecker).inScope
	calls, known := removals[scope]
	if !known {
		calls = removalCalls(scope)
		removals[scope] = calls
	}
	return slices.ContainsFunc(calls, func(call *ast.Node) bool {
		callee := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		if callee.Name().Text() == "removeAllListeners" {
			return removesAllListeners(call, registration, typeChecker)
		}
		return matchesCleanupTarget(call, registration, scope, typeChecker)
	})
}

func listenerText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

func isSameEvent(cleanEvent, regEvent *ast.Node, typeChecker *checker.Checker) bool {
	cleanupEvent := ast.SkipOuterExpressions(cleanEvent, ast.OEKAll)
	registrationEvent := ast.SkipOuterExpressions(regEvent, ast.OEKAll)
	if typeChecker != nil {
		cleanupEvent = ResolveConstAlias(cleanupEvent, typeChecker)
		registrationEvent = ResolveConstAlias(registrationEvent, typeChecker)
	}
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
	cleanupTarget := tsx.Unreparse(cleanupCallee.Expression())
	registrationTarget := tsx.Unreparse(registrationCallee.Expression())
	if typeChecker == nil {
		return listenerText(cleanupTarget) == listenerText(registrationTarget)
	}
	cleanupReceiver := ResolveConstAlias(cleanupTarget, typeChecker)
	registrationReceiver := ResolveConstAlias(registrationTarget, typeChecker)
	if cleanupReceiver == registrationReceiver {
		return true
	}
	// Two "new Bus()" initializers have the same text. Only aliases share the same initializer node.
	if ast.IsNewExpression(cleanupReceiver) || ast.IsObjectLiteralExpression(cleanupReceiver) {
		return false
	}
	if ast.IsIdentifier(cleanupReceiver) && ast.IsIdentifier(registrationReceiver) {
		cleanupSymbol := requestsql.ValueSymbol(cleanupReceiver, typeChecker)
		registrationSymbol := requestsql.ValueSymbol(registrationReceiver, typeChecker)
		if cleanupSymbol != nil && registrationSymbol != nil {
			return cleanupSymbol == registrationSymbol
		}
	} else if cleanupTarget != cleanupReceiver || registrationTarget != registrationReceiver {
		// A const holds a snapshot. Reading ref.value again at unmount can return a different element.
		return false
	}
	return listenerText(cleanupReceiver) == listenerText(registrationReceiver)
}

// Separate methods such as init(events) and reset(events) have distinct parameter symbols.
// Accept corresponding parameters only when the event and handler also match.
func matchingEmitterParameters(cleanup, registration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(cleanup) || !ast.IsIdentifier(registration) || cleanup.Text() != registration.Text() {
		return false
	}
	removeParam := listenerValueDeclaration(cleanup, typeChecker)
	addParam := listenerValueDeclaration(registration, typeChecker)
	if removeParam == nil || addParam == nil || !ast.IsParameterDeclaration(removeParam) || !ast.IsParameterDeclaration(addParam) ||
		removeParam.Initializer() != nil || addParam.Initializer() != nil {
		return false
	}
	removeMethod, addMethod := tsx.Parent(removeParam), tsx.Parent(addParam)
	if !ast.IsMethodDeclaration(removeMethod) || !ast.IsMethodDeclaration(addMethod) || removeMethod == addMethod ||
		!ast.IsClassLike(addMethod.Parent) || removeMethod.Parent != addMethod.Parent || isStatic(removeMethod) != isStatic(addMethod) {
		return false
	}
	return slices.Index(tsx.Parameters(removeMethod), removeParam) == slices.Index(tsx.Parameters(addMethod), addParam)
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
	return isSameEvent(cleanArgs[0], regArgs[0], typeChecker)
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
	cleanArgs, regArgs := tsx.Arguments(cleanupCall), tsx.Arguments(registration)
	handlerIndex := 1
	if len(cleanArgs) == 1 && len(regArgs) == 1 && cleanCallee.Name().Text() == "off" && regCallee.Name().Text() == "on" {
		// Single-event hooks accept the callback as their only argument.
		handlerIndex = 0
	} else if len(cleanArgs) < 2 || len(regArgs) < 2 || !isSameEvent(cleanArgs[0], regArgs[0], typeChecker) {
		return false
	}
	if regCallee.Name().Text() == "addEventListener" && (cleanCallee.Name().Text() != "removeEventListener" ||
		!frontendlifecycle.SameListenerCapture(registration, cleanupCall, typeChecker)) {
		return false
	}
	if !isSameEmitter(cleanupCall, registration, typeChecker) {
		cleanupReceiver := ast.SkipOuterExpressions(cleanCallee.Expression(), ast.OEKAll)
		regReceiver := ast.SkipOuterExpressions(regCallee.Expression(), ast.OEKAll)
		if typeChecker == nil || !matchingEmitterParameters(cleanupReceiver, regReceiver, typeChecker) &&
			(hook == nil || !requestsql.IsStoredReceiverAlias(cleanupReceiver, regReceiver, registration, hook, typeChecker)) {
			return false
		}
	}
	cleanupHandler := ast.SkipOuterExpressions(cleanArgs[handlerIndex], ast.OEKAll)
	registrationHandler := ast.SkipOuterExpressions(regArgs[handlerIndex], ast.OEKAll)
	if ast.IsArrowFunction(registrationHandler) || ast.IsFunctionExpression(registrationHandler) {
		return false
	}
	// this.onData.bind(this) makes a new function on every call, so matching text removes nothing.
	if isBindCall(registrationHandler) {
		return false
	}
	if typeChecker != nil && ast.IsIdentifier(cleanupHandler) && ast.IsIdentifier(registrationHandler) {
		if symbol := requestsql.ValueSymbol(registrationHandler, typeChecker); symbol != nil {
			return symbol == requestsql.ValueSymbol(cleanupHandler, typeChecker)
		}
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
	removals := listenerRemovalsOf(typeChecker).inUnmount
	calls, known := removals[enclosingFn]
	if !known {
		calls = unmountRemovals(enclosingFn, typeChecker)
		removals[enclosingFn] = calls
	}
	return slices.ContainsFunc(calls, func(call *ast.Node) bool {
		return matchesCleanupTarget(call, registration, hook, typeChecker)
	})
}

// unmountRemovals lists the removals in the unmount hooks that a component function calls itself.
func unmountRemovals(component *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var calls []*ast.Node
	collections.WalkSkippingFunctions(component, func(node *ast.Node) {
		if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) == 0 {
			return
		}
		callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
		isUnmountHook := ast.IsIdentifier(callee) && (callee.Text() == "onBeforeUnmount" || callee.Text() == "onUnmounted") || frontendlifecycle.IsFrameworkUnmountHook(node, typeChecker)
		if isUnmountHook {
			calls = append(calls, removalCalls(tsx.Unreparse(tsx.Arguments(node)[0]))...)
		}
	})
	return calls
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
			hasListenerCleanup(member.Body(), call, typeChecker) {
			return true
		}
	}
	return false
}

// A direct file-to-response pipe creates a new emitter per request. Keep the warning for
// retained streams, custom factories and explicit stream lifetime options.
func pipesNewReadStream(site listenerSite, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(receiver) || len(tsx.Arguments(receiver)) != 1 ||
		site.callee.Name().Text() == "addEventListener" {
		return false
	}
	member := tsx.Parent(site.call)
	if !ast.IsPropertyAccessExpression(member) || member.Name().Text() != "pipe" {
		return false
	}
	pipe := tsx.Parent(member)
	if !ast.IsCallExpression(pipe) || pipe.Expression() != member || !ast.IsExpressionStatement(tsx.Parent(pipe)) {
		return false
	}
	parameters := tsx.Parameters(site.handler)
	args := tsx.Arguments(pipe)
	if len(parameters) < 2 || len(args) != 1 || !ast.IsIdentifier(args[0]) ||
		listenerValueDeclaration(args[0], typeChecker) != parameters[1] {
		return false
	}
	binding := coresyntaxast.ImportedMember(receiver.Expression(), typeChecker)
	return binding != nil && binding.Exported != nil && *binding.Exported == "createReadStream" &&
		(binding.Module == "fs" || binding.Module == "node:fs")
}

func isRequestScopedEmitter(site listenerSite, typeChecker *checker.Checker) bool {
	receiver := tsx.Unreparse(site.callee.Expression())
	if ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "raw" && requestsources.IsFastifyHandler(site.handler) {
		// Fastify exposes the Node request and response as raw. Other objects can outlive this request.
		owner := tsx.Unreparse(receiver.Expression())
		if !ast.IsIdentifier(owner) {
			return false
		}
		parameters := tsx.Parameters(site.handler)
		declaration := listenerValueDeclaration(owner, typeChecker)
		return (len(parameters) > 0 && declaration == parameters[0]) || (len(parameters) > 1 && declaration == parameters[1])
	}
	if !ast.IsIdentifier(receiver) {
		return pipesNewReadStream(site, receiver, typeChecker)
	}
	switch receiver.Text() {
	case "req", "_req", "request", "_request", "res", "_res", "response", "_response", "reply", "_reply", "socket", "stream":
		// A module-level stream or socket is shared, regardless of its name.
		declaration := astkit.FirstDeclaration(receiver, typeChecker)
		return declaration == nil || tsx.FindAncestor(declaration, ast.IsFunctionLike) == site.handler
	}
	return false
}

// useEffect(() => { ... }, []) with no cleanup of any kind: the callback runs once when the component mounts.
// A cleanup that fails to remove this listener is a different bug and stays firm.
func runsOncePerMount(hook *ast.Node, typeChecker *checker.Checker) bool {
	effect := tsx.Parent(hook)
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
	return (name == "useEffect" || name == "useLayoutEffect") && ast.IsArrayLiteralExpression(dependencies) && len(dependencies.Elements()) == 0 &&
		!returnsValue(hook, typeChecker)
}

func returnsValue(hook *ast.Node, typeChecker *checker.Checker) bool {
	hooks := listenerRemovalsOf(typeChecker).returnsValue
	returns, known := hooks[hook]
	if !known {
		returns = requestsql.ContainsMatchingNode(hook, func(node *ast.Node) bool {
			return ast.IsReturnStatement(node) && node.Expression() != nil
		}, true)
		hooks[hook] = returns
	}
	return returns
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
	return site.handler != nil && site.loop == nil && site.hook == nil && isRequestScopedEmitter(site, typeChecker)
}

// Motion values return an unsubscribe function from on(), even when the project lacks their types.
func returnsMotionDisposer(site listenerSite, typeChecker *checker.Checker) bool {
	if site.loop != nil || site.callee.Name().Text() != "on" || ast.HasSyntacticModifier(site.hook, ast.ModifierFlagsAsync) {
		return false
	}
	body := site.hook.Body()
	if body != site.call {
		parent := tsx.Parent(site.call)
		if !ast.IsReturnStatement(parent) || tsx.Parent(parent) != body {
			return false
		}
	}
	hookCall := tsx.Parent(site.hook)
	effect, imported := collections.ImportedName(hookCall.Expression(), typeChecker, []string{"react"})
	if !imported || (effect != "useEffect" && effect != "useLayoutEffect") {
		return false
	}
	receiver := ResolveConstAlias(site.callee.Expression(), typeChecker)
	if !ast.IsCallExpression(receiver) {
		return false
	}
	factory, imported := collections.ImportedName(receiver.Expression(), typeChecker, []string{"motion/react", "framer-motion"})
	return imported && (factory == "useSpring" || factory == "useMotionValue")
}

func hasHookCleanup(site listenerSite, typeChecker *checker.Checker) bool {
	if site.hook == nil {
		return false
	}
	if returnsMotionDisposer(site, typeChecker) {
		return true
	}
	if requestframework.IsNonEscapingLocalTarget(site.callee, site.hook, typeChecker) {
		return true
	}
	if requestsql.HasEffectDestroyedFreshNodeCleanup(site.hook, site.callee, site.loop, typeChecker) {
		return true
	}
	scope := tsx.FindAncestor(tsx.Parent(site.hook), ast.IsFunctionLike)
	if scope == nil {
		// Vue script setup places mounted and unmounted hooks at module scope.
		mount := tsx.Unreparse(tsx.Parent(site.hook).Expression())
		if !ast.IsIdentifier(mount) || (mount.Text() != "onMounted" && mount.Text() != "onBeforeMount") {
			return false
		}
		scope = ast.GetSourceFileOfNode(site.hook).AsNode()
	}
	return hasUnmountCleanup(scope, site.call, site.hook, typeChecker)
}

func hasRegistrationCleanup(site listenerSite, typeChecker *checker.Checker) bool {
	cleanupScope := site.hook
	if cleanupScope == nil {
		cleanupScope = tsx.FindAncestor(site.call, ast.IsFunctionLike)
	}
	if cleanupScope != nil && hasListenerCleanup(cleanupScope, site.call, typeChecker) {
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
	if runsOncePerMount(hook, typeChecker) {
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
	if (method != "on" && method != "addListener" && method != "addEventListener") || len(tsx.Arguments(call)) == 0 {
		return
	}
	onlyProof := context.Scan.ProofOnly("node-event-listener-leak")
	hook := requestframework.EnclosingHookCallback(call, context.Checker)
	if onlyProof && hook == nil {
		return
	}
	site := listenerSite{
		call:    call,
		callee:  callee,
		hook:    hook,
		loop:    repeatingLoop(call, context.Checker),
		handler: requestsources.EnclosingRequestHandler(call),
	}
	if site.hook == nil && site.loop == nil && site.handler == nil {
		return
	}
	late := lateVueSubscription(site, context)
	proven := late || provesUnreleasedListener(site, context.Checker)
	if onlyProof && !proven {
		return
	}
	if method == "addEventListener" && hasOnceOrSignalOption(call, context.Checker) {
		return
	}
	if isSelfContainedTarget(site, context.Checker) || hasRegistrationCleanup(site, context.Checker) {
		return
	}
	var reason string
	var details *rule.Object
	if proven {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.UnreleasedListener)
	} else {
		reason = leakReviewReason(site, context.Checker)
	}
	message := "Event listener registered inside a repeated or per-request context without matching cleanup leaks listeners over time."
	if late {
		message = "If Vue unmounts while this mount hook is awaiting work, cleanup runs before the listener is registered. Check that the component is still mounted before subscribing."
	}
	context.Report(call, "node-event-listener-leak", message, reason, details)
}
