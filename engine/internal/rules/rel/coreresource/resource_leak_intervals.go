// The interval rule of the resource-leak checker: a `setInterval` whose handle is dropped or never cleared.
package coreresource

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	sharedresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The React and Vue cleanup rules read every timer in these files; Angular, Svelte and Solid files are
// read here, outside the lifecycle hooks their own cleanup rules cover.
var frontendFramework = jsre.MustCompile(`^(?:react|preact|vue|@vue\/.+)$`, "")
var angularInstanceDecorators = map[string]bool{"Component": true, "Directive": true}

// A service provided at the root or platform lives as long as the app, so its timer is meant to.
var appLifetimeProviders = map[string]bool{"root": true, "platform": true}
var frontendLifecycleCallbacks = map[string]bool{
	"useEffect": true, "useLayoutEffect": true, "useInsertionEffect": true, "onMounted": true, "onBeforeMount": true,
	"onUpdated": true, "onActivated": true, "watch": true, "watchEffect": true, "watchPostEffect": true,
}
var frontendLifecycleMethods = map[string]bool{
	"setup": true, "mounted": true, "created": true, "beforeMount": true, "componentDidMount": true,
	"componentDidUpdate": true, "ngOnInit": true, "ngOnChanges": true, "ngAfterViewInit": true,
	"ngAfterContentInit": true,
}
var startupFunctionNames = map[string]bool{"main": true, "bootstrap": true}

// A background timer started here is the singleton timer of the service, not one per call.
var singletonInitializerNames = map[string]bool{
	"onModuleInit": true, "onApplicationBootstrap": true, "init": true, "initialize": true, "start": true,
	"setup": true, "register": true, "listen": true,
}

// A callback of these runs once when the program starts, like top-level code.
var startupCallbackOwners = map[string]bool{"listen": true, "once": true, "then": true, "whenReady": true, "ready": true}
var reactHookName = jsre.MustCompile(`^use[A-Z]`, "")

// functionNameOf: the second result is false where the TS returns undefined.
func functionNameOf(functionNode *ast.Node) (string, bool) {
	if (ast.IsMethodDeclaration(functionNode) || ast.IsFunctionDeclaration(functionNode) || ast.IsFunctionExpression(functionNode)) &&
		functionNode.Name() != nil && ast.IsIdentifier(functionNode.Name()) {
		return functionNode.Name().Text(), true
	}
	if !ast.IsArrowFunction(functionNode) && !ast.IsFunctionExpression(functionNode) {
		return "", false
	}
	owner := tsx.Parent(functionNode)
	if (ast.IsPropertyAssignment(owner) || ast.IsVariableDeclaration(owner)) && ast.IsIdentifier(owner.Name()) {
		return owner.Name().Text(), true
	}
	return "", false
}

// A callback handed directly to a call, as opposed to one stored under a name. Nil where the TS returns undefined.
func callbackOwner(functionNode *ast.Node) *ast.Node {
	call := tsx.Parent(functionNode)
	if ast.IsCallExpression(call) && isArgumentOf(call, functionNode) {
		return call
	}
	return nil
}

type classDecorator struct {
	name string
	call *ast.Node
}

// Angular decorators by their @angular/core export name, so `Injectable as Service` and `ng.Injectable` count.
func classDecorators(classNode *ast.Node, typeChecker *checker.Checker) []classDecorator {
	decorators := []classDecorator{}
	if !ast.IsClassLike(classNode) || !ast.CanHaveDecorators(classNode) || classNode.Modifiers() == nil {
		return decorators
	}
	for _, decorator := range classNode.Modifiers().Nodes {
		if !ast.IsDecorator(decorator) {
			continue
		}
		call := tsx.Unreparse(decorator.Expression())
		if !ast.IsCallExpression(call) {
			continue
		}
		if name, ok := collections.ImportedName(tsx.Unreparse(call.Expression()), typeChecker, collections.ANGULAR_MODULES); ok && name != "" {
			decorators = append(decorators, classDecorator{name: name, call: call})
		}
	}
	return decorators
}

// The constructor of an Angular component or directive runs once per instance, like its init hooks.
func isAngularInstanceConstructor(functionNode *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsConstructorDeclaration(functionNode) {
		return false
	}
	for _, decorator := range classDecorators(tsx.Parent(functionNode), typeChecker) {
		if angularInstanceDecorators[decorator.name] {
			return true
		}
	}
	return false
}

func insideAppLifetimeService(node *ast.Node, typeChecker *checker.Checker) bool {
	classNode := tsx.FindAncestor(node, ast.IsClassLike)
	if classNode == nil {
		classNode = node
	}
	for _, decorator := range classDecorators(classNode, typeChecker) {
		var options *ast.Node
		if arguments := tsx.Arguments(decorator.call); len(arguments) > 0 {
			options = sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
		}
		if decorator.name != "Injectable" || options == nil || !ast.IsObjectLiteralExpression(options) {
			continue
		}
		if anyNode(options.Properties(), func(property *ast.Node) bool {
			return ast.IsPropertyAssignment(property) &&
				ast.IsIdentifier(property.Name()) &&
				property.Name().Text() == "providedIn" &&
				ast.IsStringLiteralLike(tsx.Unreparse(property.Initializer())) &&
				appLifetimeProviders[tsx.Unreparse(property.Initializer()).Text()]
		}) {
			return true
		}
	}
	return false
}

// React, Vue, Angular, Svelte and Solid lifecycles are covered by the frontend cleanup rules.
func insideFrontendLifecycle(node *ast.Node, typeChecker *checker.Checker) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if !ast.IsFunctionLike(current) {
			continue
		}
		name, hasName := functionNameOf(current)
		if hasName && (frontendLifecycleMethods[name] || reactHookName.Test(name)) {
			return true
		}
		if isAngularInstanceConstructor(current, typeChecker) {
			return true
		}
		owner := callbackOwner(current)
		if owner != nil {
			ownerName, hasOwnerName := coresyntaxast.CalleeName(owner, nil)
			if hasOwnerName && frontendLifecycleCallbacks[ownerName] {
				return true
			}
			if frontendlifecycle.FrameworkMountHook(owner, typeChecker) != nil {
				return true
			}
			if _, isRune := frontendlifecycle.SvelteEffectRune(owner, typeChecker); isRune {
				return true
			}
		}
	}
	return false
}

// `main()`, an immediately invoked function or a `listen(...)` callback runs once at startup, where a
// timer that lives as long as the process is intended.
func isStartupFunction(functionNode *ast.Node) bool {
	if name, hasName := functionNameOf(functionNode); hasName && startupFunctionNames[name] {
		return true
	}
	var call *ast.Node
	if ast.IsFunctionExpression(functionNode) || ast.IsArrowFunction(functionNode) {
		call = tsx.Parent(OutermostWrapper(functionNode))
	}
	if call != nil && ast.IsCallExpression(call) && sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression())) == functionNode {
		return true
	}
	owner := callbackOwner(functionNode)
	if owner == nil {
		return false
	}
	ownerName, hasOwnerName := coresyntaxast.CalleeName(owner, nil)
	return hasOwnerName && startupCallbackOwners[ownerName]
}

// A constructor or lifecycle hook runs once per instance of a singleton service, so a timer it
// starts without keeping the handle is the service's background timer.
func isSingletonInitializer(functionNode *ast.Node) bool {
	if ast.IsConstructorDeclaration(functionNode) {
		return true
	}
	name, hasName := functionNameOf(functionNode)
	return hasName && singletonInitializerNames[name]
}

// Names that reach `clearInterval`, or that get `.unref()`: an unref'd timer does not keep the process
// alive, so it is a deliberate background timer.
type handledNames struct {
	cleared       map[string]bool
	unreferenced  map[string]bool
	cleanupOwners map[*ast.Node]map[*ast.Node]bool
}

// `this` belongs to the nearest non-arrow function, so an arrow function inside an object literal keeps
// the enclosing class as the owner while an ordinary object method makes the object the owner.
func isStaticMember(node *ast.Node) bool {
	if ast.IsClassStaticBlockDeclaration(node) {
		return true
	}
	return tsx.HasModifier(node, ast.KindStaticKeyword)
}

// thisOwner returns a nil owner where the TS returns undefined.
func thisOwner(handle *ast.Node) (owner *ast.Node, isStatic bool) {
	bindsThis := false
	isStatic = false
	for current := tsx.Parent(handle); current != nil; current = tsx.Parent(current) {
		if ast.IsClassLike(current) {
			return current, isStatic
		}
		if ast.IsObjectLiteralExpression(current) && bindsThis {
			return current, false
		}
		if ast.IsFunctionLike(current) && !ast.IsArrowFunction(current) {
			bindsThis = true
		}
		if isStaticMember(current) {
			isStatic = true
		}
	}
	return nil, false
}

// `this` in a method of `const poller = { ... }` is the same object as the named receiver `poller.member`. Nil where
// the TS returns undefined.
func namedObjectDeclaration(literal *ast.Node) *ast.Node {
	wrapper := literal
	for ast.IsParenthesizedExpression(tsx.Parent(wrapper)) || ast.IsAsExpression(tsx.Parent(wrapper)) || ast.IsSatisfiesExpression(tsx.Parent(wrapper)) {
		wrapper = tsx.Parent(wrapper)
	}
	parent := tsx.Parent(wrapper)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == wrapper && ast.IsIdentifier(parent.Name()) {
		return parent
	}
	return nil
}

// declarationOf is `symbol?.valueDeclaration ?? symbol?.declarations?.[0]`.
func declarationOf(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// An inherited member resolves to its declaring class, so a derived assignment matches a base cleanup;
// a static `this` matches the explicit `Class.member` form.
func thisHandleKey(handle *ast.Node, typeChecker *checker.Checker) string {
	owner, isStatic := thisOwner(handle)
	memberName := handle.Name().Text()
	if isStatic && owner != nil {
		return "prop:" + strconv.Itoa(owner.Pos()) + ":" + memberName
	}
	var namedObject *ast.Node
	if owner != nil && ast.IsObjectLiteralExpression(owner) {
		namedObject = namedObjectDeclaration(owner)
	}
	if namedObject != nil {
		return "prop:" + strconv.Itoa(namedObject.Pos()) + ":" + memberName
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(handle); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	declaringClass := owner
	if declaration != nil && ast.IsClassLike(tsx.Parent(declaration)) {
		declaringClass = tsx.Parent(declaration)
	}
	position := "file"
	if declaringClass != nil {
		position = strconv.Itoa(declaringClass.Pos())
	}
	return "this:" + position + ":" + memberName
}

// handleKey: the second result is false where the TS returns undefined.
func handleKey(expression *ast.Node, typeChecker *checker.Checker) (string, bool) {
	handle := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if ast.IsIdentifier(handle) {
		declaration := declarationOf(typeChecker.GetSymbolAtLocation(handle))
		if declaration != nil {
			return "id:" + strconv.Itoa(declaration.Pos()) + ":" + handle.Text(), true
		}
		return "id:unbound:" + handle.Text(), true
	}
	if !ast.IsPropertyAccessExpression(handle) {
		return "", false
	}
	receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(handle.Expression()))
	if receiver.Kind == ast.KindThisKeyword || receiver.Kind == ast.KindSuperKeyword {
		return thisHandleKey(handle, typeChecker), true
	}
	if ast.IsIdentifier(receiver) {
		declaration := declarationOf(typeChecker.GetSymbolAtLocation(receiver))
		position := receiver.Text()
		if declaration != nil {
			position = strconv.Itoa(declaration.Pos())
		}
		return "prop:" + position + ":" + handle.Name().Text(), true
	}
	declaration := declarationOf(typeChecker.GetSymbolAtLocation(handle))
	position := tsx.Text(ast.GetSourceFileOfNode(handle), tsx.Unreparse(handle.Expression()))
	if declaration != nil {
		position = strconv.Itoa(declaration.Pos())
	}
	return "prop:" + position + ":" + handle.Name().Text(), true
}

// propertyCleanup returns nil owner and property where the TS returns undefined.
func propertyCleanup(handle *ast.Node, typeChecker *checker.Checker) (owner *ast.Node, property *ast.Node) {
	handle = tsx.Unreparse(handle)
	if !ast.IsPropertyAccessExpression(handle) || !ast.IsIdentifier(tsx.Unreparse(handle.Expression())) {
		return nil, nil
	}
	owner = tsx.FindAncestor(handle, ast.IsClassLike)
	if symbol := typeChecker.GetSymbolAtLocation(handle.Name()); symbol != nil && len(symbol.Declarations) > 0 {
		property = symbol.Declarations[0]
	}
	if owner != nil && property != nil && ast.IsPropertySignatureDeclaration(property) {
		return owner, property
	}
	return nil, nil
}

// Record both sides in one walk so timer aliases need resolving only once per call.
func collectIntervalUsage(context *rule.Context) (handledNames, []*ast.Node) {
	handled := handledNames{cleared: map[string]bool{}, unreferenced: map[string]bool{}, cleanupOwners: map[*ast.Node]map[*ast.Node]bool{}}
	var intervals []*ast.Node
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
		switch timerOperation(callee, context.Checker) {
		case "setInterval":
			intervals = append(intervals, node)
		case "clearInterval", "clearTimeout":
			arguments := tsx.Arguments(node)
			if len(arguments) > 0 {
				recordCleared(handled, arguments[0], context.Checker)
			}
		case "unref":
			if key, ok := handleKey(callee.Expression(), context.Checker); ok {
				handled.unreferenced[key] = true
			}
		}
		return false
	}, nil)
	return handled, intervals
}

// recordCleared notes the timer handle that a clearInterval or clearTimeout call releases.
func recordCleared(handled handledNames, handle *ast.Node, typeChecker *checker.Checker) {
	if key, ok := handleKey(handle, typeChecker); ok {
		handled.cleared[key] = true
	}
	owner, property := propertyCleanup(handle, typeChecker)
	if owner == nil {
		return
	}
	owners := handled.cleanupOwners[property]
	if owners == nil {
		owners = map[*ast.Node]bool{}
	}
	owners[owner] = true
	handled.cleanupOwners[property] = owners
}

var timerGlobals = map[string]bool{"window": true, "globalThis": true, "global": true, "self": true}

func IsIntervalCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	return timerOperation(callee, typeChecker) == "setInterval"
}

var timerMethods = jskit.SetOf("setInterval", "clearInterval", "clearTimeout")

func timerOperation(callee *ast.Node, typeChecker *checker.Checker) string {
	if member, ok := coresyntaxast.MemberAccess(callee); ok {
		name := member.Name
		if name == "unref" {
			return name
		}
		if !timerMethods[name] {
			return ""
		}
		receiver := sharedmisc.UnwrapExpression(member.Receiver)
		if ast.IsIdentifier(receiver) && timerGlobals[receiver.Text()] && coresyntaxast.IsGlobalIdentifier(receiver, typeChecker) {
			return name
		}
	} else if !ast.IsIdentifier(callee) {
		return ""
	} else if timerMethods[callee.Text()] && coresyntaxast.IsGlobalIdentifier(callee, typeChecker) {
		return callee.Text()
	}
	origin := importedReference(callee, typeChecker)
	if origin != nil && origin.moduleName == "timers" && len(origin.members) == 1 && timerMethods[origin.members[0]] {
		return origin.members[0]
	}
	return ""
}

func isDiscarded(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsExpressionStatement(parent) {
		return true
	}
	return ast.IsVoidExpression(parent) && ast.IsExpressionStatement(tsx.Parent(parent))
}

var unrefOnly = jskit.NewSet("unref")

func intervalLeaks(call *ast.Node, typeChecker *checker.Checker, handled handledNames) bool {
	node := OutermostWrapper(call)
	parent := tsx.Parent(node)
	if isDiscarded(node) {
		return true
	}
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == node && ast.IsIdentifier(parent.Name()) {
		statement := declaringStatement(parent)
		if statement == nil || IsUsingDeclaration(parent) {
			return false
		}
		// Anything beyond reading a property of the handle, clearing or returning it, ends the search.
		scope := sharedresource.ResourceScope(statement)
		for _, reference := range ReferencesTo(parent, scope, typeChecker) {
			if ReferenceKind(reference, scope, noMethods, unrefOnly) != ReferenceKindUse {
				return false
			}
		}
		return true
	}
	if !ast.IsBinaryExpression(parent) ||
		tsx.Unreparse(parent.AsBinaryExpression().Right) != node ||
		parent.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	key, hasKey := handleKey(parent.AsBinaryExpression().Left, typeChecker)
	return hasKey && !handled.cleared[key] && !handled.unreferenced[key]
}

// A constructor may defer a private startup task to a one-shot timer.
func privateStartupTimer(owner *ast.Node, typeChecker *checker.Checker) bool {
	call := callbackOwner(owner)
	if call == nil {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "setTimeout" || !coresyntaxast.IsGlobalIdentifier(callee, typeChecker) {
		return false
	}
	method := coresyntaxast.EnclosingFunction(call)
	if method == nil || !ast.IsMethodDeclaration(method) || !ast.IsPrivateIdentifier(method.Name()) {
		return false
	}
	service := tsx.Parent(method)
	if !ast.IsClassDeclaration(service) ||
		service.Name() == nil ||
		!ast.IsSourceFile(tsx.Parent(service)) ||
		tsx.HasModifier(service, ast.KindExportKeyword) {
		return false
	}
	file := ast.GetSourceFileOfNode(method)
	methodName := tsx.Text(file, method.Name())
	constructorCalls := 0
	instances := 0
	otherUse := false
	relmisc.WalkNodes(tsx.Parent(service), func(node *ast.Node) bool {
		if ast.IsPrivateIdentifier(node) && node != method.Name() && node.Text() == methodName {
			access := tsx.Parent(node)
			if ast.IsPropertyAccessExpression(access) && ast.IsCallExpression(tsx.Parent(access)) {
				if constructorOwner := coresyntaxast.EnclosingFunction(tsx.Parent(access)); constructorOwner != nil && constructorOwner.Kind == ast.KindConstructor {
					constructorCalls++
				} else {
					otherUse = true
				}
			} else {
				otherUse = true
			}
		}
		if !ast.IsIdentifier(node) || node == service.Name() || node.Text() != service.Name().Text() {
			return false
		}
		creation := tsx.Parent(node)
		if ast.IsNewExpression(creation) &&
			ast.IsVariableDeclaration(tsx.Parent(creation)) &&
			ast.IsSourceFile(tsx.Parent(tsx.Parent(tsx.Parent(tsx.Parent(creation))))) {
			instances++
		} else {
			otherUse = true
		}
		return false
	}, nil)
	return !otherUse && constructorCalls == 1 && instances == 1
}

var logicalOperators = tsx.NewKindSet(ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken)

// Code that runs on only some ticks: a branch, a loop body, a `catch`, or the right side of `&&`, `||` and `??`.
func isConditionalPath(node *ast.Node) bool {
	return ast.IsIfStatement(node) ||
		ast.IsConditionalExpression(node) ||
		ast.IsIterationStatement(node, false) ||
		node.Kind == ast.KindCaseClause || node.Kind == ast.KindDefaultClause ||
		ast.IsCatchClause(node) ||
		(ast.IsBinaryExpression(node) && logicalOperators.Has(node.AsBinaryExpression().OperatorToken.Kind))
}

// A timer whose callback ends the process on every tick stops itself: it only ticks until the exit it performs. An exit
// on a branch that may not be taken proves nothing.
func callbackExitsProcess(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	callback := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	body := callback
	if ast.IsIdentifier(callback) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(callback); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		body = nil
		if declaration != nil && ast.IsVariableDeclaration(declaration) {
			body = tsx.Unreparse(declaration.Initializer())
		} else if declaration != nil && ast.IsFunctionDeclaration(declaration) {
			body = declaration
		}
	}
	if body == nil || !ast.IsFunctionLike(body) {
		return false
	}
	exits := false
	relmisc.WalkNodes(body, func(node *ast.Node) bool {
		// An exit inside a function the callback merely defines does not run when the timer ticks.
		if !ast.IsCallExpression(node) || coresyntaxast.EnclosingFunction(node) != body {
			return false
		}
		for ancestor := tsx.Parent(node); ancestor != nil; ancestor = tsx.Parent(ancestor) {
			if ancestor == body {
				break
			}
			if isConditionalPath(ancestor) {
				return false
			}
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
		exits = exits ||
			(ast.IsPropertyAccessExpression(callee) &&
				callee.Name().Text() == "exit" &&
				ast.IsIdentifier(tsx.Unreparse(callee.Expression())) &&
				tsx.Unreparse(callee.Expression()).Text() == "process" &&
				coresyntaxast.IsGlobalIdentifier(tsx.Unreparse(callee.Expression()), typeChecker))
		return false
	}, nil)
	return exits
}

// CheckIntervals is `checkIntervals`; the TS (sourceFile, file, checker, findings) arguments are context.File, rel.RelativeFile(context), context.Checker and context.Emit.
func CheckIntervals(context *rule.Context) {
	if !strings.Contains(context.Text, "setInterval") {
		return
	}
	if importsModule(context.File, func(moduleName string) bool { return frontendFramework.Test(moduleName) }) {
		return
	}
	handled, intervals := collectIntervalUsage(context)
	for _, node := range intervals {
		owner := coresyntaxast.EnclosingFunction(node)
		if owner == nil || isStartupFunction(owner) || insideFrontendLifecycle(node, context.Checker) {
			continue
		}
		if insideAppLifetimeService(node, context.Checker) || callbackExitsProcess(node, context.Checker) {
			continue
		}
		if isDiscarded(OutermostWrapper(node)) && isSingletonInitializer(owner) {
			continue
		}
		if !intervalLeaks(node, context.Checker, handled) {
			continue
		}
		finding := sharedresource.FindingAt(
			context.File,
			rel.RelativeFile(context),
			node,
			"interval-not-cleared",
			"This setInterval handle is discarded or never passed to clearInterval, so the timer keeps running after its owner is gone and each call adds another. Keep the handle and clear it when the owner stops.",
		)
		assignment := tsx.Parent(OutermostWrapper(node))
		var cleanupOwner, cleanupProperty *ast.Node
		if ast.IsBinaryExpression(assignment) {
			cleanupOwner, cleanupProperty = propertyCleanup(assignment.AsBinaryExpression().Left, context.Checker)
		}
		if cleanupOwner != nil && handled.cleanupOwners[cleanupProperty][cleanupOwner] {
			finding.Set("contextualReason", "Another method clears this timer field on the same record type. Verify that cleanup receives this instance.")
		} else if isDiscarded(OutermostWrapper(node)) && privateStartupTimer(owner, context.Checker) {
			finding.Set("contextualReason", "This timer starts from the constructor of a module-level instance. Check whether it should run for the lifetime of the application.")
		}
		context.Emit(finding)
	}
}
