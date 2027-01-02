package coreboundary

import (
	"maps"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	requestnodeperf "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	resource "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A child process whose spawn fails emits 'error' on the next tick. With no listener
// the parent process crashes, so every spawned process needs one or must be handed on.
func alwaysEmitting(member string) bool { return member == "spawn" || member == "fork" }

// exec and execFile report a failed spawn through their callback.
func callbackAccepting(member string) bool { return member == "exec" || member == "execFile" }

func spawningModules(module string) bool { return module == "child_process" || module == "cross-spawn" }

func listenerMethods(method string) bool {
	switch method {
	case "on", "once", "addListener", "prependListener", "prependOnceListener":
		return true
	}
	return false
}

// Array methods that run their callback before returning. A literal can prove the
// callback never runs, for example a single item reduced without an initial value.
func synchronousIterator(method string, receiver *ast.Node, hasInitial bool, typeChecker *checker.Checker) bool {
	switch method {
	case "every", "filter", "find", "findIndex", "flatMap", "forEach", "map", "reduce", "some":
		if !ast.IsArrayLiteralExpression(receiver) {
			return true
		}
	case "findLast", "findLastIndex", "reduceRight":
		if !ast.IsArrayLiteralExpression(receiver) {
			receiverType := typeChecker.GetTypeAtLocation(receiver)
			return typeChecker.IsArrayType(receiverType) || checker.IsTupleType(receiverType)
		}
	default:
		return false
	}
	required := 1
	if !hasInitial && (method == "reduce" || method == "reduceRight") {
		required++
	}
	for _, item := range receiver.Elements() {
		// A spread can supply arbitrarily many entries, just like a nonliteral array.
		if item.Kind == ast.KindSpreadElement {
			return true
		}
		if item.Kind == ast.KindOmittedExpression && !strings.HasPrefix(method, "find") {
			continue
		}
		required--
		if required == 0 {
			return true
		}
	}
	return false
}

// How many local helper calls deep a listener registration is followed.
const maxHelperDepth = 4

type requireBindingEvidence struct {
	binding                   model.ModuleBinding
	firstWrite                *int
	topLevelInitializationEnd *int
}

// RequireBindings maps a symbol to its evidence; a present key with a nil value is the TS "cached undefined".
type RequireBindings map[*ast.Symbol]*requireBindingEvidence

func isNodeRequire(expression *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.IsUnshadowedGlobal(expression, "require", typeChecker) {
		return true
	}
	if !ast.IsIdentifier(expression) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !ast.IsVariableDeclarationList(declaration.Parent) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	factory := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(initializer.Expression()), typeChecker, nil)
	return factory != nil && factory.Module == "module" && factory.Exported != nil && *factory.Exported == "createRequire"
}

// A global CommonJS require or an immutable require created by Node.
func requiredModule(node *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if node == nil || !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 1 {
		return nil
	}
	specifier := tsx.Unreparse(tsx.Arguments(node)[0])
	if !isNodeRequire(sharedmisc.UnwrapExpression(node.Expression()), typeChecker) || !ast.IsStringLiteralLike(specifier) {
		return nil
	}
	return &model.ModuleBinding{Module: securitybindings.ModuleName(specifier.Text()), Exported: new("*")}
}

func requiredDeclaration(declaration *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if ast.IsVariableDeclaration(declaration) {
		return requiredModule(sharedmisc.UnwrapExpression(declaration.Initializer()), typeChecker)
	}
	if !ast.IsBindingElement(declaration) || declaration.AsBindingElement().DotDotDotToken != nil || !ast.IsObjectBindingPattern(declaration.Parent) {
		return nil
	}
	variable := declaration.Parent.Parent
	if !ast.IsVariableDeclaration(variable) {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(variable.Initializer())
	member := declaration.AsBindingElement().PropertyName
	if member == nil {
		member = declaration.Name()
	}
	owner := requiredModule(initializer, typeChecker)
	if owner != nil && ast.IsIdentifier(member) {
		return &model.ModuleBinding{Module: owner.Module, Exported: new(member.Text())}
	}
	return nil
}

func firstBindingWrite(sourceFile *ast.SourceFile, symbol *ast.Symbol, typeChecker *checker.Checker) *int {
	var firstWrite *int
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !taintpath.IsReassigned(statement, symbol, typeChecker, false, nil) {
			continue
		}
		// Only a top-level expression proves the write cannot run before that statement starts.
		if !ast.IsExpressionStatement(statement) {
			return new(int(math.MinInt))
		}
		if firstWrite == nil {
			firstWrite = new(statement.Pos())
		}
	}
	return firstWrite
}

func topLevelInitializationEnd(declaration *ast.Node) *int {
	if !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && ast.IsSourceFile(statement.Parent) {
		return new(declaration.End())
	}
	return nil
}

// A var can have uninitialized redeclarations. A second initializer gives it an unknown value.
func requireBindingEvidenceFor(expression *ast.Node, typeChecker *checker.Checker, bindings RequireBindings) *requireBindingEvidence {
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil {
		return nil
	}
	if cached, found := bindings[symbol]; found {
		return cached
	}
	var declaration *ast.Node
	for _, candidate := range symbol.Declarations {
		if ast.IsVariableDeclaration(candidate) && candidate.Initializer() == nil {
			continue
		}
		if declaration != nil {
			declaration = nil
			break
		}
		declaration = candidate
	}
	var evidence *requireBindingEvidence
	if declaration != nil {
		if binding := requiredDeclaration(declaration, typeChecker); binding != nil {
			evidence = &requireBindingEvidence{
				binding:                   *binding,
				firstWrite:                firstBindingWrite(ast.GetSourceFileOfNode(expression), symbol, typeChecker),
				topLevelInitializationEnd: topLevelInitializationEnd(declaration),
			}
		}
	}
	bindings[symbol] = evidence
	return evidence
}

func requiredBindingAt(evidence *requireBindingEvidence, topLevelPosition *int) *model.ModuleBinding {
	if evidence == nil {
		return nil
	}
	if evidence.firstWrite == nil || (topLevelPosition != nil && evidence.topLevelInitializationEnd != nil &&
		*topLevelPosition >= *evidence.topLevelInitializationEnd && *topLevelPosition < *evidence.firstWrite) {
		return &evidence.binding
	}
	return nil
}

// The module export a callee stands for: `spawn`, `run` (an alias), `cp.spawn`, `cp['spawn']` or
// `require('child_process').spawn`. The default export of `child_process` is the module object.
// topLevelPosition is nil when the TS argument is undefined; the result is nil for undefined.
func ModuleExport(expression *ast.Node, checker *checker.Checker, bindings RequireBindings, topLevelPosition *int) *model.ModuleBinding {
	node := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(node) {
		binding := coresyntaxast.ResolveImportedBinding(node, checker, nil)
		if binding == nil {
			binding = requiredBindingAt(requireBindingEvidenceFor(node, checker, bindings), topLevelPosition)
		}
		if binding != nil && binding.Exported != nil && *binding.Exported == "default" {
			return &model.ModuleBinding{Module: binding.Module, Exported: new("*")}
		}
		return binding
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		owner := ModuleExport(node.Expression(), checker, bindings, topLevelPosition)
		member, found := coresyntaxast.StaticMemberName(node)
		if owner != nil && owner.Exported != nil && *owner.Exported == "*" && found {
			return &model.ModuleBinding{Module: owner.Module, Exported: &member}
		}
		return nil
	}
	return requiredModule(node, checker)
}

func memberWriteOwner(expression *ast.Node, typeChecker *checker.Checker, bindings RequireBindings, topLevelPosition int) *model.ModuleBinding {
	if owner := ModuleExport(expression, typeChecker, bindings, &topLevelPosition); owner != nil {
		return owner
	}
	alias := sharedmisc.UnwrapExpression(expression)
	if !ast.IsIdentifier(alias) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(alias)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !ast.IsVariableDeclarationList(declaration.Parent) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	statement := declaration.Parent.Parent
	if initializer == nil || !ast.IsIdentifier(initializer) || !ast.IsVariableStatement(statement) {
		return nil
	}
	sourceSymbol := typeChecker.GetSymbolAtLocation(initializer)
	if sourceSymbol == nil || sourceSymbol.ValueDeclaration == nil {
		return nil
	}
	// A direct alias captures the namespace value at initialization, before any provably later rebind.
	source := sourceSymbol.ValueDeclaration
	if !ast.IsVariableDeclaration(source) || source.Initializer() == nil {
		return nil
	}
	sourceStatement := source.Parent.Parent
	if ast.IsVariableStatement(sourceStatement) && ast.IsSourceFile(statement.Parent) &&
		sourceStatement.Parent == statement.Parent && sourceStatement.Pos() < statement.Pos() {
		evidence := requireBindingEvidenceFor(initializer, typeChecker, bindings)
		if evidence != nil && (evidence.firstWrite == nil || statement.Pos() < *evidence.firstWrite) {
			return &evidence.binding
		}
	}
	return nil
}

// A replaced member of one module leaves the other alone.
func replacementKey(module, member string) string {
	return module + ":" + member
}

type spawnOrigin struct {
	member      string
	replacement string
}

// The member a call spawns with and the replacement that would stand in for it.
func spawnedMember(call *ast.Node, typeChecker *checker.Checker, bindings RequireBindings) *spawnOrigin {
	var position *int
	if isTopLevelCall(call) {
		position = new(call.Pos())
	}
	origin := ModuleExport(call.Expression(), typeChecker, bindings, position)
	if origin == nil || origin.Exported == nil || *origin.Exported == "" {
		return nil
	}
	exported := *origin.Exported
	// cross-spawn 7 is itself spawn (a default import or the required module) and also has .spawn.
	if origin.Module == "cross-spawn" {
		if exported == "*" || exported == "spawn" {
			return &spawnOrigin{"spawn", replacementKey(origin.Module, exported)}
		}
		return nil
	}
	if origin.Module != "child_process" {
		return nil
	}
	member := childProcessMember(call, exported, typeChecker)
	if member == "" {
		return nil
	}
	return &spawnOrigin{member, replacementKey(origin.Module, member)}
}

// A callable or unknown value may be the callback, an argument array or options object cannot.
func mayBeCallback(value *ast.Node, typeChecker *checker.Checker) bool {
	valueType := typeChecker.GetTypeAtLocation(value)
	if valueType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return true
	}
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	for _, member := range members {
		if len(typeChecker.GetCallSignatures(member)) == 0 {
			return false
		}
	}
	return len(members) > 0
}

func childProcessMember(call *ast.Node, member string, typeChecker *checker.Checker) string {
	if alwaysEmitting(member) {
		return member
	}
	if !callbackAccepting(member) {
		return ""
	}
	// The first argument names the command. Later values can be callbacks, including bound functions.
	for index, argument := range tsx.Arguments(call) {
		value := sharedmisc.UnwrapExpression(argument)
		if index > 0 && (ast.IsFunctionLike(value) || mayBeCallback(value, typeChecker)) {
			return ""
		}
	}
	return member
}

// Nonliteral event names could be 'error'.
func registersErrorListener(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	eventName := sharedmisc.UnwrapExpression(arguments[0])
	return !ast.IsStringLiteralLike(eventName) || eventName.Text() == "error"
}

// child.on, child['on'] or child[key] with node as the receiver.
func memberAccessOn(node *ast.Node) *ast.Node {
	access := tsx.Parent(node)
	if (ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) && tsx.Unreparse(access.Expression()) == node {
		return access
	}
	return nil
}

// (() => { ... })(), also through parentheses, as or !.
func isImmediatelyInvoked(fn *ast.Node) bool {
	callee := resource.OutermostWrapper(fn)
	parent := tsx.Parent(callee)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == callee
}

// handlers.forEach(run), Array.from(handlers, run) or new Promise(run) call run before returning.
func runsDuringCall(argument *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(argument)
	if ast.IsNewExpression(call) {
		arguments := tsx.Arguments(call)
		return len(arguments) > 0 && tsx.Unreparse(arguments[0]) == argument &&
			coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(call.Expression()), "Promise", typeChecker)
	}
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	arguments := tsx.Arguments(call)
	if method == "from" && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "Array", typeChecker) {
		return len(arguments) > 1 && tsx.Unreparse(arguments[1]) == argument
	}
	return len(arguments) > 0 && tsx.Unreparse(arguments[0]) == argument &&
		synchronousIterator(method, sharedmisc.UnwrapExpression(callee.Expression()), len(arguments) > 1, typeChecker)
}

// A method, a property holding an arrow function or a class field holding a function.
func methodMember(fn *ast.Node) *ast.Node {
	if ast.IsMethodDeclaration(fn) {
		return fn
	}
	parent := tsx.Parent(resource.OutermostWrapper(fn))
	if ast.IsPropertyAssignment(parent) || ast.IsPropertyDeclaration(parent) {
		return parent
	}
	return nil
}

func methodName(member *ast.Node) (string, bool) {
	if !ast.IsMethodDeclaration(member) && !ast.IsPropertyAssignment(member) && !ast.IsPropertyDeclaration(member) {
		return "", false
	}
	name := member.Name()
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		return name.Text(), true
	}
	return "", false
}

// What a call names for a function declaration, a variable holding a function, a method or a constructor.
func helperDeclaration(fn *ast.Node) *ast.Node {
	// A class expression is constructed through its variable.
	if ast.IsConstructorDeclaration(fn) {
		if ast.IsClassDeclaration(fn.Parent) {
			return fn.Parent
		}
		return ownerBinding(fn.Parent)
	}
	if member := methodMember(fn); member != nil {
		return member
	}
	if ast.IsFunctionDeclaration(fn) && fn.Name() != nil {
		return fn
	}
	if !ast.IsFunctionExpression(fn) && !ast.IsArrowFunction(fn) {
		return nil
	}
	initializer := resource.OutermostWrapper(fn)
	parent := tsx.Parent(initializer)
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) && tsx.Unreparse(parent.Initializer()) == initializer {
		return parent
	}
	return nil
}

func isDeclaredBy(node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(node)
	return symbol != nil && slices.Contains(symbol.Declarations, declaration)
}

// The declaration naming a method's object or class.
func ownerBinding(owner *ast.Node) *ast.Node {
	if ast.IsClassDeclaration(owner) {
		return owner
	}
	parent := tsx.Parent(resource.OutermostWrapper(owner))
	if ast.IsVariableDeclaration(parent) {
		return parent
	}
	return nil
}

// Trust a method name alone only on the owner itself, through this inside it or through its binding.
func callsMethod(callee, member *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	called, known := coresyntaxast.StaticMemberName(callee)
	declared, named := methodName(member)
	if called != declared || known != named {
		return false
	}
	if ast.IsPropertyAccessExpression(callee) && isDeclaredBy(callee.Name(), member, typeChecker) {
		return true
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	owner := tsx.Parent(member)
	if receiver.Kind == ast.KindThisKeyword {
		return callee.Pos() >= owner.Pos() && callee.End() <= owner.End()
	}
	binding := ownerBinding(owner)
	return binding != nil && isDeclaredBy(receiver, binding, typeChecker)
}

// Calls naming a helper, constructions included, and calls that run a callback before returning.
func callsRunning(declaration, scope *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var calls []*ast.Node
	// An overloaded function has several declarations. The implementation is not the symbol's value declaration.
	namesHelper := func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && isDeclaredBy(node, declaration, typeChecker)
	}
	_, isMethod := methodName(declaration)
	relmisc.WalkNodes(scope, func(node *ast.Node) bool {
		if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
			callee := sharedmisc.UnwrapExpression(node.Expression())
			if (isMethod && callsMethod(callee, declaration, typeChecker)) || (!isMethod && namesHelper(callee)) {
				calls = append(calls, node)
			}
		} else if ast.IsIdentifier(node) {
			argument := resource.OutermostWrapper(node)
			if runsDuringCall(argument, typeChecker) && namesHelper(node) {
				calls = append(calls, tsx.Parent(argument))
			}
		}
		return false
	}, nil)
	return calls
}

// The function that declares a helper, or scope when no function sits between them.
func declaringScopeOf(declaration, scope *ast.Node) *ast.Node {
	current := tsx.Parent(declaration)
	for current != scope && !ast.IsFunctionLike(current) {
		current = tsx.Parent(current)
	}
	return current
}

// The latest position where a local helper runs. A const helper exists only after its declaration:
// an earlier call counts only when its declaring scope runs that call afterwards.
// Repeating a helper in the trail is recursion, which adds no way in from outside.
func helperRunPosition(fn, scope *ast.Node, typeChecker *checker.Checker, trail map[*ast.Node]bool) *int {
	declaration := helperDeclaration(fn)
	if declaration == nil || trail[declaration] {
		return nil
	}
	// Giving up on a deep chain proves nothing, so count it as in time.
	if len(trail) >= maxHelperDepth {
		return new(int(math.MaxInt))
	}
	deeper := maps.Clone(trail)
	deeper[declaration] = true
	declaringScope := declaringScopeOf(declaration, scope)
	var latest *int
	for _, call := range callsRunning(declaration, scope, typeChecker) {
		position := runPosition(call, scope, typeChecker, deeper)
		if position == nil {
			continue
		}
		// Function declarations are hoisted, and a method exists as soon as its object does.
		_, isMethod := methodName(declaration)
		declared := ast.IsFunctionDeclaration(declaration) || isMethod || call.Pos() >= declaration.End()
		if !declared {
			var localPosition int
			if local := runPosition(call, declaringScope, typeChecker, deeper); local != nil {
				localPosition = *local
			}
			declared = localPosition >= declaration.End()
		}
		if declared && (latest == nil || *position > *latest) {
			latest = position
		}
	}
	return latest
}

// Where in scope the node runs in the same tick. A callback handed to other code may run too late or never.
func runPosition(node, scope *ast.Node, typeChecker *checker.Checker, trail map[*ast.Node]bool) *int {
	for current := tsx.Parent(node); current != scope; current = tsx.Parent(current) {
		if !ast.IsFunctionLike(current) {
			continue
		}
		if isImmediatelyInvoked(current) || runsDuringCall(resource.OutermostWrapper(current), typeChecker) {
			continue
		}
		return helperRunPosition(current, scope, typeChecker, trail)
	}
	return new(node.Pos())
}

// An argument, return, property assignment or destructuring hands the value to code this rule cannot see.
type processUse string

const (
	plainUse    processUse = "plain"
	listenerUse processUse = "listener"
	escapingUse processUse = "escapes"
)

func useOf(reference *ast.Node) processUse {
	node := resource.OutermostWrapper(reference)
	access := memberAccessOn(node)
	if access == nil {
		return escapingUse
	}
	method, known := coresyntaxast.StaticMemberName(access)
	if !known {
		return escapingUse
	}
	wrapper := resource.OutermostWrapper(access)
	call := tsx.Parent(wrapper)
	if !listenerMethods(method) || !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != wrapper {
		return plainUse
	}
	if registersErrorListener(call) {
		return listenerUse
	}
	// Listener methods return the emitter, so child.on('close', f).on('error', g) still registers one.
	chained := tsx.Parent(resource.OutermostWrapper(call))
	if ast.IsPropertyAccessExpression(chained) || ast.IsElementAccessExpression(chained) {
		return useOf(call)
	}
	// The chain's value is the process itself. Passed to a call, returned or stored in an alias, it has been handed on.
	if ast.IsCallExpression(chained) || ast.IsNewExpression(chained) || ast.IsReturnStatement(chained) ||
		ast.IsVariableDeclaration(chained) || ast.IsBinaryExpression(chained) {
		return escapingUse
	}
	return plainUse
}

func declarationLacksErrorListener(declaration *ast.Node, typeChecker *checker.Checker) bool {
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	scope := coreresource.ResourceScope(statement)
	for _, reference := range resource.ReferencesTo(declaration, scope, typeChecker) {
		use := useOf(reference)
		if use == escapingUse || (use == listenerUse && runPosition(reference, scope, typeChecker, map[*ast.Node]bool{}) != nil) {
			return false
		}
	}
	return true
}

// spawn(...) on its own, or spawn(...).unref(): nothing can have attached a listener.
func resultIsUnheld(call *ast.Node) bool {
	node := resource.OutermostWrapper(call)
	parent := tsx.Parent(node)
	if ast.IsExpressionStatement(parent) || (ast.IsVoidExpression(parent) && ast.IsExpressionStatement(tsx.Parent(parent))) {
		return true
	}
	access := memberAccessOn(node)
	if access == nil {
		return false
	}
	method, known := coresyntaxast.StaticMemberName(access)
	if !known {
		return false
	}
	wrapper := resource.OutermostWrapper(access)
	outer := tsx.Parent(wrapper)
	if !ast.IsCallExpression(outer) || tsx.Unreparse(outer.Expression()) != wrapper {
		return false
	}
	if listenerMethods(method) {
		return !registersErrorListener(outer) && resultIsUnheld(outer)
	}
	return method == "unref" && isStatement(outer)
}

func isStatement(call *ast.Node) bool {
	return ast.IsExpressionStatement(tsx.Parent(call))
}

func lacksErrorListener(call *ast.Node, typeChecker *checker.Checker) bool {
	wrapper := resource.OutermostWrapper(call)
	parent := tsx.Parent(wrapper)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == wrapper {
		return declarationLacksErrorListener(parent, typeChecker)
	}
	return resultIsUnheld(call)
}

// exec and execFile keep an internal 'error' listener, so a failed spawn goes unnoticed instead of crashing.
func failureMessage(member string) string {
	if callbackAccepting(member) {
		return "Node handles " + member + "() spawn errors internally. Here no callback or application error listener receives the failure, and a failed spawn can skip the 'exit' event. Pass a callback or add child.on('error', ...)."
	}
	return "This " + member + "() child process has no 'error' listener. If the spawn fails (a missing binary, no permission), Node emits 'error' and, with no listener, the parent process crashes. Add child.on('error', ...) or wait with events.once(child, 'exit')."
}

func isTopLevelCall(call *ast.Node) bool {
	expression := resource.OutermostWrapper(call)
	parent := tsx.Parent(expression)
	if ast.IsExpressionStatement(parent) {
		return ast.IsSourceFile(tsx.Parent(parent))
	}
	if ast.IsVoidExpression(parent) {
		statement := tsx.Parent(resource.OutermostWrapper(parent))
		return ast.IsExpressionStatement(statement) && ast.IsSourceFile(tsx.Parent(statement))
	}
	if !ast.IsVariableDeclaration(parent) || tsx.Unreparse(parent.Initializer()) != expression {
		return false
	}
	statement := parent.Parent.Parent
	return ast.IsVariableStatement(statement) && ast.IsSourceFile(statement.Parent)
}

func memberWritePosition(node *ast.Node) *int {
	target := resource.OutermostWrapper(node)
	if !ast.IsAssignmentTarget(target) {
		return nil
	}
	assignment := tsx.Parent(target)
	if !ast.IsBinaryExpression(assignment) || tsx.Unreparse(assignment.AsBinaryExpression().Left) != target {
		return new(int(math.MinInt))
	}
	operator := assignment.AsBinaryExpression().OperatorToken.Kind
	// The original built-in method is truthy and non-nullish.
	if operator == ast.KindBarBarEqualsToken || operator == ast.KindQuestionQuestionEqualsToken {
		return nil
	}
	statement := tsx.Parent(resource.OutermostWrapper(assignment))
	if !ast.IsExpressionStatement(statement) {
		return new(int(math.MinInt))
	}
	if ast.IsSourceFile(statement.Parent) {
		return new(assignment.Pos())
	}
	branch := statement
	if ast.IsBlock(statement.Parent) {
		branch = statement.Parent
	}
	conditional := branch.Parent
	if ast.IsIfStatement(conditional) && conditional.AsIfStatement().ThenStatement == branch &&
		sharedmisc.UnwrapExpression(conditional.AsIfStatement().Expression).Kind == ast.KindFalseKeyword {
		return nil
	}
	return new(int(math.MinInt))
}

func receiverSymbol(expression *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	receiver := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(receiver) {
		return typeChecker.GetSymbolAtLocation(receiver)
	}
	return nil
}

// Where an alias read its method from the module object. Named imports never read it there.
func aliasMemberRead(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	seen := map[*ast.Symbol]bool{}
	for {
		symbol := typeChecker.GetSymbolAtLocation(identifier)
		if symbol == nil || symbol.ValueDeclaration == nil || seen[symbol] {
			return nil
		}
		declaration := symbol.ValueDeclaration
		if ast.IsBindingElement(declaration) {
			return declaration
		}
		if !ast.IsVariableDeclaration(declaration) {
			return nil
		}
		initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
		if initializer == nil {
			return nil
		}
		if !ast.IsIdentifier(initializer) {
			return declaration
		}
		seen[symbol] = true
		identifier = initializer
	}
}

func topLevelReadPosition(read *ast.Node) *int {
	if ast.IsCallExpression(read) {
		if isTopLevelCall(read) {
			return new(read.Pos())
		}
		return nil
	}
	declaration := read
	if ast.IsBindingElement(read) {
		declaration = read.Parent.Parent
	}
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && ast.IsSourceFile(statement.Parent) {
		return new(declaration.Pos())
	}
	return nil
}

// Only a read that provably runs before every replacement still holds the built-in method.
func mayReadReplacement(read *ast.Node, firstWrite int) bool {
	position := topLevelReadPosition(read)
	return position == nil || *position >= firstWrite
}

// Windows ships these, so starting them does not fail in practice.
func systemShell(command string) bool {
	switch strings.ToLower(command) {
	case "taskkill", "cmd", "cmd.exe":
		return true
	}
	return false
}

func runsShellLine(command *ast.Node, arguments []*ast.Node) bool {
	if !ast.IsStringLiteralLike(command) || (command.Text() != "sh" && command.Text() != "bash") || len(arguments) < 2 {
		return false
	}
	list := sharedmisc.UnwrapExpression(arguments[1])
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) == 0 {
		return false
	}
	first := tsx.Unreparse(list.Elements()[0])
	return ast.IsStringLiteralLike(first) && first.Text() == "-c"
}

// forwardsArguments reports `spawn("bun", ["run", ...args])`, which passes its caller's arguments on.
func forwardsArguments(arguments []*ast.Node) bool {
	if len(arguments) < 2 {
		return false
	}
	list := sharedmisc.UnwrapExpression(arguments[1])
	return ast.IsArrayLiteralExpression(list) && slices.ContainsFunc(list.Elements(), func(element *ast.Node) bool {
		return ast.IsSpreadElement(tsx.Unreparse(element))
	})
}

// launchOptionsLiteral is the object literal behind an options value: written in place, or a const nothing changes.
func launchOptionsLiteral(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value = sharedmisc.UnwrapExpression(value)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	literal := sharedmisc.ConstInitializer(value, typeChecker)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) ||
		requestnode.MayWriteLimit(literal, value, []string{"shell", "stdio"}, nil, typeChecker) {
		return nil
	}
	return literal
}

// launchOptions is the options literal of a launch, or nil when it has none. It is unknown when the call passes
// options that cannot be read here.
func launchOptions(arguments []*ast.Node, typeChecker *checker.Checker) (options *ast.Node, unknown bool) {
	const optionsIndex = 2
	if slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return nil, true
	}
	if len(arguments) > optionsIndex {
		options = launchOptionsLiteral(arguments[optionsIndex], typeChecker)
		return options, options == nil
	}
	if len(arguments) < optionsIndex {
		return nil, false
	}
	// The list of arguments may be left out, so the second place can hold either.
	if options = launchOptionsLiteral(arguments[1], typeChecker); options != nil {
		return options, false
	}
	return nil, typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(arguments[1]), "shell") != nil
}

func inheritsOutput(options *ast.Node, lookup *coresyntaxast.EffectivePropertyOptions) bool {
	stdio, _ := coresyntaxast.EffectiveProperty(options, "stdio", lookup, 0)
	if stdio == nil || !ast.IsPropertyAssignment(stdio) {
		return false
	}
	value := sharedmisc.UnwrapExpression(stdio.Initializer())
	if !ast.IsArrayLiteralExpression(value) {
		return ast.IsStringLiteralLike(value) && value.Text() == "inherit"
	}
	// stdin can be redirected independently. Descriptors 1 and 2 are the
	// numeric equivalents of inheriting stdout and stderr in their own slots.
	streams := value.Elements()
	if len(streams) < 3 || ast.IsSpreadElement(streams[0]) {
		return false
	}
	inherited := func(stream *ast.Node, descriptor string) bool {
		stream = sharedmisc.UnwrapExpression(stream)
		return ast.IsStringLiteralLike(stream) && stream.Text() == "inherit" ||
			ast.IsNumericLiteral(stream) && stream.Text() == descriptor
	}
	return inherited(streams[1], "1") && inherited(streams[2], "2")
}

// mayStartShell reports options that turn the shell on, or that may do so out of sight.
func mayStartShell(options *ast.Node, lookup *coresyntaxast.EffectivePropertyOptions) bool {
	shell, unknown := coresyntaxast.EffectiveProperty(options, "shell", lookup, 0)
	if shell == nil {
		return unknown
	}
	return !ast.IsPropertyAssignment(shell) || sharedmisc.UnwrapExpression(shell.Initializer()).Kind != ast.KindFalseKeyword
}

// A script's current directory and its own source directory already exist.
// Require a named directory or a caller-supplied path, including a final
// component supplied to Node's path.join or path.resolve.
func externalLaunchDirectory(directory *ast.Node, typeChecker *checker.Checker) bool {
	directory = sharedmisc.UnwrapExpression(directory)
	if ast.IsIdentifier(directory) {
		if initializer := sharedmisc.ConstInitializer(directory, typeChecker); initializer != nil {
			directory = initializer
		}
	}
	if ast.IsCallExpression(directory) {
		binding := coresyntaxast.ImportedMember(directory.Expression(), typeChecker)
		arguments := tsx.Arguments(directory)
		if len(arguments) == 0 || binding == nil || binding.Module != "path" || binding.Exported == nil ||
			(*binding.Exported != "join" && *binding.Exported != "resolve") {
			return false
		}
		directory = sharedmisc.UnwrapExpression(arguments[len(arguments)-1])
	}
	if ast.IsStringLiteralLike(directory) {
		name := path.Base(path.Clean(strings.ReplaceAll(directory.Text(), "\\", "/")))
		return name != "." && name != ".." && name != "/" && !strings.HasSuffix(name, ":")
	}
	if !ast.IsIdentifier(directory) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(directory)
	return symbol != nil && symbol.ValueDeclaration != nil && symbol.ValueDeclaration.Kind == ast.KindParameter
}

// A detached child that the script explicitly stops waiting for is background
// work. A failed launch can still end the parent before that work even starts.
func detachedAndUnreferenced(call, options *ast.Node, lookup *coresyntaxast.EffectivePropertyOptions, typeChecker *checker.Checker) bool {
	detached, unknown := coresyntaxast.EffectiveProperty(options, "detached", lookup, 0)
	if unknown || detached == nil || !ast.IsPropertyAssignment(detached) || detached.Parent != options ||
		sharedmisc.UnwrapExpression(detached.Initializer()).Kind != ast.KindTrueKeyword || inheritsOutput(options, lookup) {
		return false
	}
	unrefs := func(node *ast.Node) bool {
		access := memberAccessOn(resource.OutermostWrapper(node))
		if access == nil {
			return false
		}
		method, _ := coresyntaxast.StaticMemberName(access)
		return method == "unref" && isImmediatelyInvoked(access)
	}
	if unrefs(call) {
		return true
	}
	declaration := tsx.Parent(resource.OutermostWrapper(call))
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	scope := coreresource.ResourceScope(declaration.Parent.Parent)
	for _, use := range resource.ReferencesTo(declaration, scope, typeChecker) {
		if unrefs(use) && runPosition(use, scope, typeChecker, map[*ast.Node]bool{}) != nil {
			return true
		}
	}
	return false
}

// A script that catches exceptions and observes completion of a fixed command
// still misses the asynchronous error event when that command cannot start.
func scriptCatchesLaunch(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) > 1 && !ast.IsObjectLiteralExpression(arguments[1]) {
		list := arguments[1]
		if !ast.IsArrayLiteralExpression(list) {
			return false
		}
		for _, argument := range list.Elements() {
			if !ast.IsStringLiteralLike(argument) {
				return false
			}
		}
	}
	declaration := tsx.Parent(call)
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	statement := declaration.Parent.Parent
	block := statement.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(block) || !ast.IsTryStatement(block.Parent) {
		return false
	}
	attempt := block.Parent.AsTryStatement()
	if attempt.TryBlock != block || attempt.CatchClause == nil || len(tsx.Statements(attempt.CatchClause.AsCatchClause().Block)) == 0 {
		return false
	}
	statements := tsx.Statements(block)
	next := slices.Index(statements, statement) + 1
	if next == 0 || next >= len(statements) || !ast.IsExpressionStatement(statements[next]) {
		return false
	}
	observer := statements[next].Expression()
	if !ast.IsCallExpression(observer) || ast.IsOptionalChain(observer) || len(tsx.Arguments(observer)) != 2 {
		return false
	}
	access := observer.Expression()
	method, _ := coresyntaxast.StaticMemberName(access)
	event := tsx.Arguments(observer)[0]
	if !listenerMethods(method) || !ast.IsStringLiteralLike(event) || (event.Text() != "close" && event.Text() != "exit") {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(access.Expression())
	return symbol != nil && symbol.ValueDeclaration == declaration
}

func hasNulArgument(arguments []*ast.Node) bool {
	if len(arguments) < 2 {
		return false
	}
	list := sharedmisc.UnwrapExpression(arguments[1])
	return ast.IsArrayLiteralExpression(list) && slices.ContainsFunc(list.Elements(), func(element *ast.Node) bool {
		argument := sharedmisc.UnwrapExpression(element)
		return ast.IsStringLiteralLike(argument) && strings.ContainsRune(argument.Text(), 0)
	})
}

// launchCanFail reports a spawn or fork whose crash on a failed start is worth reporting. A shell always starts and
// reports a missing command by exit code, and a wrapper that forwards a caller's command and its output already ends
// with that command's error.
func launchCanFail(call *ast.Node, member string, typeChecker *checker.Checker, developerScript bool) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	command := sharedmisc.UnwrapExpression(arguments[0])
	literalCommand := ast.IsStringLiteralLike(command)
	// Node rejects an empty command or a NUL in argv synchronously, before
	// there is a child process that could emit an unhandled error.
	if literalCommand && (command.Text() == "" || strings.ContainsRune(command.Text(), 0) || systemShell(command.Text())) {
		return false
	}
	if hasNulArgument(arguments) {
		return false
	}
	// This program is running, so its own binary exists, and `sh -c` is a shell by another name.
	if tsx.Text(ast.GetSourceFileOfNode(command), command) == "process.execPath" || runsShellLine(command, arguments) {
		return false
	}
	// Only spawn takes a shell; fork always starts Node itself.
	takesShell := member == "spawn"
	options, unknown := launchOptions(arguments, typeChecker)
	if options == nil {
		if developerScript && takesShell && literalCommand && !unknown {
			return scriptCatchesLaunch(call, typeChecker)
		}
		return !developerScript && (!unknown || !takesShell)
	}
	lookup := &coresyntaxast.EffectivePropertyOptions{Checker: typeChecker, ResolveSpread: func(spread *ast.Node) *ast.Node {
		return launchOptionsLiteral(spread, typeChecker)
	}}
	if takesShell && mayStartShell(options, lookup) {
		return false
	}
	if developerScript {
		if !takesShell || !literalCommand || options.Parent != call {
			return false
		}
		// Even a locally installed tool can fail to start in a missing directory.
		cwd, _ := coresyntaxast.EffectiveProperty(options, "cwd", lookup, 0)
		external := cwd != nil && ast.IsPropertyAssignment(cwd) && cwd.Parent == options && externalLaunchDirectory(cwd.Initializer(), typeChecker)
		if !external && !detachedAndUnreferenced(call, options, lookup, typeChecker) && !scriptCatchesLaunch(call, typeChecker) {
			return false
		}
	}
	forwarded := !literalCommand || forwardsArguments(arguments)
	return !forwarded || !inheritsOutput(options, lookup)
}

// A script run by hand to test something, where a failed launch is seen at once by whoever ran it.
var (
	handRunTestFile = jsre.MustCompile(`(?:^|/)test-[^/]*\.[cm]?[jt]sx?$`, "i")
	testFolder      = jsre.MustCompile(`(?:^|/)(?:test|e2e|fixtures)/`, "i")
)

func runsOnlyInTests(context *rule.Context, file string) bool {
	return handRunTestFile.Test(file) || testFolder.Test(file) ||
		seccore.IsTestSource(context.FS(), context.Scan.CurrentDirectory, context.FileName())
}

func CheckChildProcesses(context *rule.Context, file string) []*rule.Finding {
	sourceFile := context.File
	text := sourceFile.Text()
	if (!strings.Contains(text, "child_process") && !strings.Contains(text, "cross-spawn")) || coreresource.IsIgnoredSource(context.FS(), sourceFile, file) {
		return nil
	}
	requireBindings := RequireBindings{}
	// Only direct top-level statements establish order. Other writes can affect any call.
	firstMemberWrite := map[string]int{}
	type spawnCall struct {
		call *ast.Node
		spawnOrigin
	}
	var calls []spawnCall
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			if spawned := spawnedMember(node, context.Checker, requireBindings); spawned != nil {
				calls = append(calls, spawnCall{node, *spawned})
			}
			return false
		}
		if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
			return false
		}
		member, _ := coresyntaxast.StaticMemberName(node)
		if !alwaysEmitting(member) && !callbackAccepting(member) {
			return false
		}
		position := memberWritePosition(node)
		if position == nil {
			return false
		}
		owner := memberWriteOwner(node.Expression(), context.Checker, requireBindings, *position)
		if owner != nil && spawningModules(owner.Module) && owner.Exported != nil && *owner.Exported == "*" {
			key := replacementKey(owner.Module, member)
			if previous, found := firstMemberWrite[key]; !found || *position < previous {
				firstMemberWrite[key] = *position
			}
		} else if *position == math.MinInt {
			// Different require bindings can share the namespace object before either is rebound.
			symbol := receiverSymbol(node.Expression(), context.Checker)
			if evidence := requireBindings[symbol]; evidence != nil && evidence.binding.Exported != nil && *evidence.binding.Exported == "*" {
				firstMemberWrite[replacementKey(evidence.binding.Module, member)] = *position
			}
		}
		return false
	}, nil)
	var findings []*rule.Finding
	for _, spawned := range calls {
		callee := sharedmisc.UnwrapExpression(spawned.call.Expression())
		read := spawned.call
		if ast.IsIdentifier(callee) {
			read = aliasMemberRead(callee, context.Checker)
		}
		if firstWrite, found := firstMemberWrite[spawned.replacement]; read != nil && found && mayReadReplacement(read, firstWrite) {
			continue
		}
		if !lacksErrorListener(spawned.call, context.Checker) {
			continue
		}
		finding := coreresource.FindingAt(sourceFile, file, spawned.call, "child-process-without-error-listener", failureMessage(spawned.member))
		if alwaysEmitting(spawned.member) && !runsOnlyInTests(context, file) &&
			launchCanFail(spawned.call, spawned.member, context.Checker, requestnodeperf.IsDeveloperScript(context, sourceFile)) {
			finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.UnheardLaunchFailure)
		}
		findings = append(findings, finding)
	}
	return findings
}
