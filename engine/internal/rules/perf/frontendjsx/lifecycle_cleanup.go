package frontendjsx

// Component cleanup rules for Angular, Lit, Solid and Svelte: a setup hook starts a timer, socket,
// observer, subscription or global listener, and nothing in the program can release it.
// - angular-missing-cleanup
// - lit-missing-cleanup
// - solid-missing-cleanup
// - svelte-missing-cleanup
// A handle kept in a variable or field counts as released as soon as anything other than one of its own
// non-releasing methods reads it, so a cleanup in another hook, a helper or a returned function keeps the
// finding away.

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode2"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// cleanupFramework is the TS type CleanupFramework = MountFramework | 'angular' | 'lit'.
type cleanupFramework string

const (
	cleanupFrameworkAngular cleanupFramework = "angular"
	cleanupFrameworkLit     cleanupFramework = "lit"
	cleanupFrameworkSolid   cleanupFramework = cleanupFramework(frontendlifecycle.MountFrameworkSolid)
	cleanupFrameworkSvelte  cleanupFramework = cleanupFramework(frontendlifecycle.MountFrameworkSvelte)
)

// cleanupRule is one value of the TS record CLEANUP_RULES.
type cleanupRule struct {
	ruleID string
	owner  string
	advice string
}

// cleanupRuleOf is CLEANUP_RULES[framework].
func cleanupRuleOf(framework cleanupFramework) cleanupRule {
	switch framework {
	case cleanupFrameworkAngular:
		return cleanupRule{
			ruleID: "angular-missing-cleanup",
			owner:  "component is destroyed",
			advice: "Release it in `ngOnDestroy` or in an `inject(DestroyRef).onDestroy()` callback.",
		}
	case cleanupFrameworkLit:
		return cleanupRule{
			ruleID: "lit-missing-cleanup",
			owner:  "element leaves the page",
			advice: "Release it in `disconnectedCallback`.",
		}
	case cleanupFrameworkSolid:
		return cleanupRule{
			ruleID: "solid-missing-cleanup",
			owner:  "component or effect is disposed",
			advice: "Release it in an `onCleanup` callback.",
		}
	default:
		return cleanupRule{
			ruleID: "svelte-missing-cleanup",
			owner:  "component is destroyed",
			advice: "Return a cleanup function that releases it, or release it in `onDestroy`.",
		}
	}
}

// Angular runs these once per component or directive instance, and ngOnChanges on every input change.
var angularSetupMethods = jskit.NewSet("ngOnInit", "ngOnChanges", "ngAfterViewInit", "ngAfterContentInit")

// `renderer.listen('window', ...)` outlives the component; a listener on its own element goes with it.
var globalListenTargets = jskit.NewSet("window", "document", "body")

const angularTeardown = "ngOnDestroy"
const maxBaseDepth = 5

type handleKind string

const (
	handleDiscarded handleKind = "discarded"
	handleBinding   handleKind = "binding"
	handleField     handleKind = "field"
)

// handle is the TS union Handle: Symbol is set for a binding, Name for a field.
type handle struct {
	kind   handleKind
	symbol *ast.Symbol
	name   string
}

// nodeText is `node.getText()`.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// Where the acquisition keeps its handle; nil when it flows somewhere the rule cannot follow.
func handleOf(acquisition *ast.Node, typeChecker *checker.Checker) *handle {
	node := coreresource.OutermostWrapper(acquisition)
	parent := tsx.Parent(node)
	if ast.IsExpressionStatement(parent) {
		return &handle{kind: handleDiscarded}
	}
	if ast.IsVoidExpression(parent) && ast.IsExpressionStatement(tsx.Parent(parent)) {
		return &handle{kind: handleDiscarded}
	}
	var target *ast.Node
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == node {
		target = parent.Name()
	} else if ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Right) == node &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		target = callsyntax.SkipOuterExpressions(parent.AsBinaryExpression().Left)
	}
	if target == nil {
		return nil
	}
	if ast.IsIdentifier(target) {
		symbol := typeChecker.GetSymbolAtLocation(target)
		if symbol == nil {
			return nil
		}
		return &handle{kind: handleBinding, symbol: symbol}
	}
	if !ast.IsPropertyAccessExpression(target) {
		return nil
	}
	field, ok := frontendlifecycle.ThisField(target)
	if !ok || field == "" {
		return nil
	}
	return &handle{kind: handleField, name: field}
}

func isAssignmentTarget(reference *ast.Node) bool {
	parent := tsx.Parent(coreresource.OutermostWrapper(reference))
	return ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Left) == coreresource.OutermostWrapper(reference) &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
}

// `socket.send()` or `observer.observe(el)` uses the handle without releasing it; any other read may.
func mayReleaseThrough(reference *ast.Node, release string) bool {
	if isAssignmentTarget(reference) {
		return false
	}
	parent := tsx.Parent(reference)
	return !(ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == reference && parent.Name().Text() != release)
}

func calledMethod(reference *ast.Node) string {
	parent := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != reference {
		return ""
	}
	return parent.Name().Text()
}

// repeats: the reference sits in a loop or in the callback of an array method.
func repeats(reference *ast.Node) bool {
	return tsx.FindAncestor(reference, func(ancestor *ast.Node) bool {
		if !ast.IsCallExpression(ancestor) {
			return coresyntaxast.IsLoopStatement(ancestor)
		}
		method, _ := collections.CalleeName(ancestor)
		return method == "forEach" || method == "map"
	}) != nil
}

// `this.timer` or `this['timer']`; ok is false for the TS undefined.
func thisMember(node *ast.Node) (string, bool) {
	if ast.IsPropertyAccessExpression(node) {
		return frontendlifecycle.ThisField(node)
	}
	if ast.IsElementAccessExpression(node) &&
		node.Expression().Kind == ast.KindThisKeyword &&
		ast.IsStringLiteralLike(node.AsElementAccessExpression().ArgumentExpression) {
		return node.AsElementAccessExpression().ArgumentExpression.Text(), true
	}
	return "", false
}

// scopeUses are the identifiers, fields of `this` and listener removals below one scope, read once for every resource
// that its hooks start.
type scopeUses struct {
	// bindings holds the identifiers by name, apart from the names of variable declarations.
	bindings map[string][]*ast.Node
	// symbols holds the identifiers of one name by what they refer to, resolved when a handle of that name asks.
	symbols  map[string]map[*ast.Symbol][]*ast.Node
	fields   map[string][]*ast.Node
	removals []listenerRemoval
}

type listenerRemoval struct {
	call   *ast.Node
	target string
}

var scopeUsesKey = rule.NewKey[map[*ast.Node]*scopeUses]("frontendjsx.scope-uses")

func usesIn(scope *ast.Node, typeChecker *checker.Checker) *scopeUses {
	scopes := scopeUsesKey.InChecker(typeChecker, func() map[*ast.Node]*scopeUses { return map[*ast.Node]*scopeUses{} })
	if known := scopes[scope]; known != nil {
		return known
	}
	uses := &scopeUses{bindings: map[string][]*ast.Node{}, symbols: map[string]map[*ast.Symbol][]*ast.Node{}, fields: map[string][]*ast.Node{}}
	collections.WalkAll(scope, func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			if parent := tsx.Parent(node); !ast.IsVariableDeclaration(parent) || parent.Name() != node {
				uses.bindings[node.Text()] = append(uses.bindings[node.Text()], node)
			}
		} else if member, ok := thisMember(node); ok {
			uses.fields[member] = append(uses.fields[member], node)
		} else if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
			node.Expression().Name().Text() == "removeEventListener" {
			target := nodeText(requestnode2.ResolveConstAlias(node.Expression().Expression(), typeChecker))
			uses.removals = append(uses.removals, listenerRemoval{call: node, target: target})
		}
	})
	scopes[scope] = uses
	return uses
}

func (uses *scopeUses) references(binding *handle, typeChecker *checker.Checker) []*ast.Node {
	if binding.kind == handleField {
		return uses.fields[binding.name]
	}
	name := binding.symbol.Name
	bySymbol := uses.symbols[name]
	if bySymbol == nil {
		bySymbol = map[*ast.Symbol][]*ast.Node{}
		for _, node := range uses.bindings[name] {
			symbol := requestsql.ValueSymbol(node, typeChecker)
			bySymbol[symbol] = append(bySymbol[symbol], node)
		}
		uses.symbols[name] = bySymbol
	}
	return bySymbol[binding.symbol]
}

func handleMayBeReleased(binding *handle, leak *frontendlifecycle.Leak, scopes []*ast.Node, typeChecker *checker.Checker) bool {
	if binding.kind == handleDiscarded {
		return false
	}
	stopsWatching := false
	watched := 0
	for _, scope := range scopes {
		for _, node := range usesIn(scope, typeChecker).references(binding, typeChecker) {
			if mayReleaseThrough(node, leak.Release) {
				return true
			}
			switch calledMethod(node) {
			case "unobserve":
				stopsWatching = true
			case "observe":
				watched++
				if repeats(node) {
					watched++
				}
			}
		}
	}
	// An observer that stops watching its only element holds nothing more.
	return leak.Release == "disconnect" && stopsWatching && watched == 1
}

// `const unsubscribe = store.subscribe(...)`: Svelte stores hand back the unsubscriber as a function.
func frameworkLeakOf(node *ast.Node, framework cleanupFramework, context *rule.Context) *frontendlifecycle.Leak {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
		return nil
	}
	method := node.Expression().Name().Text()
	if framework == cleanupFrameworkSvelte && method == "subscribe" &&
		perfanalysis.DeclaredInPackage(context.FS(), node.Expression(), context.Checker, []string{"svelte"}) {
		return &frontendlifecycle.Leak{Label: "store.subscribe()", Release: ""}
	}
	if framework != cleanupFrameworkAngular || method != "listen" {
		return nil
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return nil
	}
	target := callsyntax.SkipOuterExpressions(arguments[0])
	if !ast.IsStringLiteralLike(target) || !globalListenTargets.Has(target.Text()) {
		return nil
	}
	if perfanalysis.DeclaredInPackage(context.FS(), node.Expression(), context.Checker, []string{"@angular/core"}) {
		return &frontendlifecycle.Leak{Label: "Renderer2.listen('" + target.Text() + "')", Release: ""}
	}
	return nil
}

func hasShorthandCapture(options *ast.Node) bool {
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == "capture" {
			return true
		}
	}
	return false
}

// Inline handlers are dom-listener-without-cleanup's; a named handler leaks only when the class never
// removes a listener for that event from that target.
func globalListenerLeaks(call *ast.Node, scopes []*ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	var handler, event *ast.Node
	if len(arguments) > 1 {
		handler = callsyntax.SkipOuterExpressions(arguments[1])
	}
	if len(arguments) > 0 {
		event = callsyntax.SkipOuterExpressions(arguments[0])
	}
	if handler == nil || ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler) {
		return false
	}
	if event == nil || !ast.IsStringLiteralLike(event) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	var optionsArgument *ast.Node
	if len(arguments) > 2 {
		optionsArgument = arguments[2]
	}
	options := frontendlifecycle.ListenerOptions(optionsArgument, typeChecker)
	capture, captureKnown := frontendlifecycle.ListenerCapture(options)
	if !captureKnown && !hasShorthandCapture(options) {
		return false
	}
	// A signal or once-only registration can release itself.
	if frontendlifecycle.ListenerMayRelease(options, typeChecker) {
		return false
	}
	// `const target = window; target.removeEventListener(...)` removes from the same target.
	target := nodeText(requestnode2.ResolveConstAlias(call.Expression().Expression(), typeChecker))
	registered := listener{event: event.Text(), handler: handler, capture: capture, captureKnown: captureKnown}
	for _, scope := range scopes {
		for _, removal := range usesIn(scope, typeChecker).removals {
			if removal.target == target && mayRemoveListener(removal.call, registered, typeChecker) {
				return false
			}
		}
	}
	return true
}

// listener is one registration. captureKnown is false where the TS capture is undefined.
type listener struct {
	event                 string
	handler               *ast.Node
	capture, captureKnown bool
}

// A computed event name or handler expression could still name this listener.
func mayRemoveListener(removal *ast.Node, registered listener, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(removal)
	var removedEvent, removedHandler *ast.Node
	if len(arguments) > 0 {
		removedEvent = callsyntax.SkipOuterExpressions(arguments[0])
	}
	if len(arguments) > 1 {
		removedHandler = callsyntax.SkipOuterExpressions(arguments[1])
	}
	if removedEvent != nil && ast.IsStringLiteralLike(removedEvent) && removedEvent.Text() != registered.event {
		return false
	}
	if removedHandler == nil {
		return removedEvent != nil && ast.IsSpreadElement(removedEvent)
	}
	var removedOptionsArgument *ast.Node
	if len(arguments) > 2 {
		removedOptionsArgument = arguments[2]
	}
	removedCapture, removedCaptureKnown := frontendlifecycle.ListenerCapture(frontendlifecycle.ListenerOptions(removedOptionsArgument, typeChecker))
	if registered.captureKnown && removedCaptureKnown && removedCapture != registered.capture {
		return false
	}
	if !isNamedReference(registered.handler) || !isNamedReference(removedHandler) {
		return true
	}
	return frontendlifecycle.SameValue(registered.handler, removedHandler, typeChecker)
}

// `onScroll`, `this.onScroll` or `this.handlers.scroll`: a reference whose identity can be compared.
func isNamedReference(expression *ast.Node) bool {
	if ast.IsIdentifier(expression) {
		return true
	}
	member, ok := coresyntaxast.MemberAccess(expression)
	return ok &&
		(member.Receiver.Kind == ast.KindThisKeyword || isNamedReference(callsyntax.SkipOuterExpressions(member.Receiver)))
}

// The code that can release what a hook starts. `unknownBase` marks a class whose inherited teardown the rule
// cannot read, so a handle kept on `this` or a listener may be released there.
type releaseScope struct {
	scopes      []*ast.Node
	unknownBase bool
}

func leakOfSite(node *ast.Node, framework cleanupFramework, release releaseScope, context *rule.Context) *frontendlifecycle.Leak {
	leak := frameworkLeakOf(node, framework, context)
	if leak == nil {
		leak = frontendlifecycle.LeakOfNode(node, context.Checker)
	}
	if leak == nil {
		return nil
	}
	// The Angular subscription rule owns RxJS subscriptions, and interval-not-cleared already reads Lit timers.
	if framework == cleanupFrameworkAngular && leak.Release == "unsubscribe" {
		return nil
	}
	if framework == cleanupFrameworkLit && leak.Release == "clearInterval" {
		return nil
	}
	if leak.Release == "removeEventListener" {
		ownsListeners := framework == cleanupFrameworkAngular || framework == cleanupFrameworkLit
		if !ownsListeners || release.unknownBase || !ast.IsCallExpression(node) {
			return nil
		}
		if globalListenerLeaks(node, release.scopes, context.Checker) {
			return leak
		}
		return nil
	}
	binding := handleOf(node, context.Checker)
	if binding == nil || (binding.kind == handleField && release.unknownBase) {
		return nil
	}
	if handleMayBeReleased(binding, leak, release.scopes, context.Checker) {
		return nil
	}
	return leak
}

func reportSetupLeaks(setup *ast.Node, hook string, framework cleanupFramework, release releaseScope, context *rule.Context) {
	cleanup := cleanupRuleOf(framework)
	collections.WalkSkippingFunctions(setup, func(node *ast.Node) {
		leak := leakOfSite(node, framework, release, context)
		if leak == nil {
			return
		}
		context.Report(
			node,
			cleanup.ruleID,
			"`"+hook+"` starts `"+leak.Label+"` and nothing releases it, so it keeps running after the "+cleanup.owner+" and every new instance adds another. "+cleanup.advice,
			leak.Reason,
			nil,
		)
	})
}

type mountSetup struct {
	body      *ast.Node
	framework cleanupFramework
}

var namedMountSetups = rule.NewKey[map[mountSetup]bool]("frontendjsx.named-mount-setups")

func namedMountSetup(reference *ast.Node, framework cleanupFramework, context *rule.Context) *ast.Node {
	body := frontendlifecycle.CleanupBody(reference, context.Checker).Node
	if body == nil {
		return nil
	}
	setup := tsx.Parent(body)
	// Calling a generator only creates an iterator. Neither framework advances it.
	if function := setup.BodyData(); function != nil && function.AsteriskToken != nil {
		return nil
	}
	symbol := sharedmisc.SymbolOf(reference, context.Checker)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	binding := &handle{kind: handleBinding, symbol: symbol}
	for _, use := range usesIn(context.File.AsNode(), context.Checker).references(binding, context.Checker) {
		if ast.IsAssignmentTarget(sharedmisc.OutermostExpression(use)) {
			return nil
		}
	}
	// Multiple hooks can register one setup, but the leak has just one source location.
	seen := namedMountSetups.InFile(context, func() map[mountSetup]bool { return map[mountSetup]bool{} })
	key := mountSetup{body: body, framework: framework}
	if seen[key] {
		return nil
	}
	seen[key] = true
	return setup
}

// `onMount(() => ...)` from svelte or solid-js, Solid's effects and Svelte's `$effect` rune.
func CheckMountHookCleanup(call *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	callback := callsyntax.SkipOuterExpressions(arguments[0])
	if ast.IsIdentifier(callback) {
		if !requestsql.MayImport(context.File, "solid-js", context.Checker) && !requestsql.MayImport(context.File, "svelte", context.Checker) {
			return
		}
	} else if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return
	}
	var framework cleanupFramework
	var hook string
	if mount := frontendlifecycle.FrameworkMountHook(call, context.Checker); mount != nil {
		framework = cleanupFramework(mount.Framework)
		hook = mount.Hook
	} else if rune, ok := frontendlifecycle.SvelteEffectRune(call, context.Checker); ok && rune != "" {
		framework = cleanupFrameworkSvelte
		hook = rune
	}
	if framework == "" || hook == "" {
		return
	}
	if ast.IsIdentifier(callback) {
		if framework != cleanupFrameworkSolid && hook != "onMount" {
			return
		}
		callback = namedMountSetup(callback, framework, context)
		if callback == nil {
			return
		}
	}
	reportSetupLeaks(callback, hook, framework, releaseScope{scopes: []*ast.Node{ast.GetSourceFileOfNode(call).AsNode()}, unknownBase: false}, context)
}

func callsSuperMethod(method *ast.Node, name string) bool {
	calls := false
	collections.WalkAll(method, func(node *ast.Node) {
		calls = calls ||
			(ast.IsCallExpression(node) &&
				ast.IsPropertyAccessExpression(node.Expression()) &&
				node.Expression().Expression().Kind == ast.KindSuperKeyword &&
				node.Expression().Name().Text() == name)
	})
	return calls
}

// extendsBase is `current.heritageClauses?.find(clause => clause.token === ExtendsKeyword)?.types[0]`.
func extendsBase(current *ast.Node) *ast.Node {
	clauses := current.ClassLikeData().HeritageClauses
	if clauses == nil {
		return nil
	}
	for _, clause := range clauses.Nodes {
		if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
			continue
		}
		types := clause.AsHeritageClause().Types
		if types == nil || len(types.Nodes) == 0 {
			return nil
		}
		return types.Nodes[0]
	}
	return nil
}

func classDeclarationOf(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetTypeAtLocation(expression).Symbol()
	if symbol == nil {
		return nil
	}
	for _, candidate := range symbol.Declarations {
		if ast.IsClassLike(candidate) {
			return candidate
		}
	}
	return nil
}

// Angular runs an inherited ngOnDestroy unless the class overrides it without calling super.ngOnDestroy(),
// so the base classes whose teardown runs can release what the class starts.
func angularReleaseScope(classNode *ast.Node, typeChecker *checker.Checker) releaseScope {
	scopes := []*ast.Node{classNode}
	current := classNode
	for depth := 0; depth < maxBaseDepth; depth++ {
		base := extendsBase(current)
		if base == nil {
			return releaseScope{scopes: scopes, unknownBase: false}
		}
		var teardown *ast.Node
		for _, member := range current.Members() {
			if name, ok := perfanalysis.PropertyName(member); ast.IsMethodDeclaration(member) && ok && name == angularTeardown {
				teardown = member
				break
			}
		}
		if teardown != nil && !callsSuperMethod(teardown, angularTeardown) {
			return releaseScope{scopes: scopes, unknownBase: false}
		}
		declaration := classDeclarationOf(base.Expression(), typeChecker)
		if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			break
		}
		scopes = append(scopes, declaration)
		current = declaration
	}
	return releaseScope{scopes: scopes, unknownBase: true}
}

func checkClassSetupMethods(classNode *ast.Node, framework cleanupFramework, setupMethods *jskit.Set[string], release releaseScope, context *rule.Context) {
	for _, member := range classNode.Members() {
		isConstructor := ast.IsConstructorDeclaration(member) && framework == cleanupFrameworkAngular
		var hook string
		var hasHook bool
		if isConstructor {
			hook, hasHook = "constructor", true
		} else {
			hook, hasHook = perfanalysis.PropertyName(member)
		}
		isSetup := isConstructor || (ast.IsMethodDeclaration(member) && hasHook && hook != "" && setupMethods.Has(hook))
		if !isSetup || !hasHook || hook == "" || member.Body() == nil {
			continue
		}
		reportSetupLeaks(member.Body(), hook, framework, release, context)
	}
}

// Called for an Angular @Component or @Directive class: each instance runs its constructor and init hooks.
func CheckAngularLifecycleCleanup(classNode *ast.Node, context *rule.Context) {
	release := angularReleaseScope(classNode, context.Checker)
	checkClassSetupMethods(classNode, cleanupFrameworkAngular, angularSetupMethods, release, context)
}

func CheckLitLifecycleCleanup(classNode *ast.Node, context *rule.Context) {
	if frontendlifecycle.IsLitElementClass(classNode, context.Checker) {
		checkClassSetupMethods(classNode, cleanupFrameworkLit, frontendlifecycle.LIT_SETUP_METHODS, releaseScope{scopes: []*ast.Node{classNode}, unknownBase: false}, context)
	}
}
