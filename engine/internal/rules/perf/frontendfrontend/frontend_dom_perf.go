// DOM and bundle-size performance rules for browser code:
// - dom-layout-thrashing
// - dom-listener-without-cleanup
// - dom-unthrottled-scroll-resize
// - frontend-barrel-heavy-import Every rule rests on the lib.dom declaration behind a name (or on
// the import it comes from), never on the name alone.
package frontendfrontend

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendjsx"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// loopStatement is a ForStatement, ForOfStatement, ForInStatement, WhileStatement or DoStatement.
type loopStatement = *ast.Node

// heavyBarrel is an import of a package whose root import is heavy: what to do instead, and why the finding may be
// a false alarm.
type heavyBarrel struct {
	advice string
	// reason is "" where the TS leaves it undefined.
	reason string
}

var clientFrameworkModules = func() *jskit.Set[string] {
	modules := jskit.NewSet[string]()
	for _, group := range [][]string{collections.REACT_MODULES, collections.VUE_MODULES, collections.ANGULAR_MODULES, {"svelte", "solid-js"}} {
		for _, name := range group {
			modules.Add(name)
		}
	}
	return modules
}()

var heavyClientBarrels = map[string]string{
	"lodash": "Import individual functions (e.g. `import debounce from 'lodash/debounce'`) or use `lodash-es`.",
	"moment": "Switch to `date-fns`, `dayjs`, or native `Intl.DateTimeFormat` to avoid shipping all locales.",
}

var fontawesomeIconPackage = jsre.MustCompile(`^@fortawesome\/[^/]+-svg-icons$`, "")

const fontawesomeNamespaceAdvice = "Import icons by name; a namespace import with dynamic lookups keeps every icon in the bundle."
const muiIconsRoot = "@mui/icons-material"
const muiIconsAdvice = "Use path imports (e.g. `import Delete from '@mui/icons-material/Delete'`)."
const muiIconsNamedReason = "Dev builds and some bundler setups load every icon module behind the root import, so prefer path imports."

var highFreqEvents = jskit.NewSet("scroll", "resize", "mousemove", "wheel", "touchmove", "touchstart")
var blockingTouchEvents = jskit.NewSet("wheel", "touchmove", "touchstart")
var layoutReadProps = jskit.NewSet(
	"offsetTop",
	"offsetLeft",
	"offsetWidth",
	"offsetHeight",
	"clientTop",
	"clientLeft",
	"clientWidth",
	"clientHeight",
	"scrollTop",
	"scrollLeft",
	"scrollWidth",
	"scrollHeight",
)
var computedStyleGeometryProp = jsre.MustCompile(
	`^(?:width|height|top|left|right|bottom|transform|margin(?:Top|Right|Bottom|Left)?|padding(?:Top|Right|Bottom|Left)?|border(?:Top|Right|Bottom|Left)?Width)$`, "")
var layoutReadMethods = jskit.NewSet("getBoundingClientRect", "getClientRects")
var domWriteMethods = jskit.NewSet(
	"setAttribute",
	"add",
	"remove",
	"toggle",
	"replace",
	"appendChild",
	"insertBefore",
	"removeChild",
	"append",
	"prepend",
)

// Newer lib.dom versions declare style properties on CSSStyleProperties instead of
// CSSStyleDeclaration.
var cssStyleOwner = jsre.MustCompile(`^CSSStyle(?:Declaration|Properties)$`, "")
var domWriteProps = jskit.NewSet("className", "innerHTML", "textContent")

// Location.replace navigates away and is not a DOM mutation, so methods only count on these owners.
var domMutationOwners = jskit.NewSet("Element", "Node", "DOMTokenList", "ChildNode", "ParentNode")
var schedulingCalls = jskit.NewSet("requestAnimationFrame", "setTimeout")
var elementIterables = jskit.NewSet("Array", "ReadonlyArray", "NodeList", "NodeListOf")

const listenerReason = "Fine when this runs once for the lifetime of the app (bootstrap code); a leak when the function runs per component or per navigation."
const cheapHandlerReason = "The handler measures no layout, so it may be cheap enough to run on every event; dismiss it if it is."
const unknownHandlerReason = "This check could not follow the handler to its body, so its cost could not be judged."
const lodashNamedReason = "A build-time plugin (babel-plugin-lodash, lodash-webpack-plugin) can rewrite named imports."

// --- DOM
// -----------------------------------------------------------------------------------------------------

func isComputedStyleCall(node *ast.Node, typeChecker *checker.Checker) bool {
	call := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return false
	}
	name, hasName := collections.CalleeName(call)
	return hasName && name == "getComputedStyle" && collections.IsBrowserGlobal(call.Expression(), typeChecker)
}

// `getComputedStyle(el).width` and `getComputedStyle(el).getPropertyValue(...)`; the bare call
// reads nothing. Nil where the TS returns undefined.
func computedStyleReadOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsPropertyAccessExpression(node) {
		isGeometry := computedStyleGeometryProp.Test(node.Name().Text())
		if isGeometry && isComputedStyleCall(node.Expression(), typeChecker) {
			return node
		}
		return nil
	}
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	isValueLookup := ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "getPropertyValue"
	if isValueLookup && isComputedStyleCall(callee.Expression(), typeChecker) {
		return node
	}
	return nil
}

// layoutReadOf returns nil where the TS returns undefined.
func layoutReadOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	computedStyleRead := computedStyleReadOf(node, typeChecker)
	if computedStyleRead != nil {
		return computedStyleRead
	}
	if ast.IsPropertyAccessExpression(node) && layoutReadProps.Has(node.Name().Text()) {
		if collections.DeclaredInDomLibrary(collections.DomSymbolOf(node, typeChecker)) {
			return node
		}
		return nil
	}
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	isLayoutMethod := ast.IsPropertyAccessExpression(callee) && layoutReadMethods.Has(callee.Name().Text())
	if isLayoutMethod && collections.DeclaredInDomLibrary(collections.DomSymbolOf(callee, typeChecker)) {
		return node
	}
	return nil
}

func isDomWrite(node *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		target := ast.SkipOuterExpressions(node.AsBinaryExpression().Left, ast.OEKAll)
		if !ast.IsPropertyAccessExpression(target) {
			return false
		}
		symbol := collections.DomSymbolOf(target, typeChecker)
		if !collections.DeclaredInDomLibrary(symbol) {
			return false
		}
		owner, _ := collections.OwnerNameOf(symbol)
		return cssStyleOwner.Test(owner) || domWriteProps.Has(target.Name().Text())
	}
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || !domWriteMethods.Has(callee.Name().Text()) {
		return false
	}
	symbol := collections.DomSymbolOf(callee, typeChecker)
	owner, hasOwner := collections.OwnerNameOf(symbol)
	return collections.DeclaredInDomLibrary(symbol) && hasOwner && domMutationOwners.Has(owner)
}

func IsLoop(node *ast.Node) bool {
	return ast.IsForStatement(node) ||
		ast.IsForOfStatement(node) ||
		ast.IsForInStatement(node) ||
		ast.IsWhileStatement(node) ||
		ast.IsDoStatement(node)
}

// The outer loop's walk already covers inner loops, so reporting both would duplicate the finding.
func hasEnclosingLoop(loopNode loopStatement) bool {
	for current := tsx.Parent(loopNode); current != nil && !ast.IsFunctionLike(current); current = tsx.Parent(current) {
		if IsLoop(current) {
			return true
		}
	}
	return false
}

func CheckLayoutThrashing(loopNode *ast.Node, context *rule.Context) {
	if hasEnclosingLoop(loopNode) {
		return
	}
	// The enclosing forEach callback's walk already covers this loop.
	callback := coresyntaxast.EnclosingFunction(loopNode)
	// `cards.forEach(((card) => ...) as Handler)`: the call sits above any parentheses or type assertions.
	var caller *ast.Node
	if callback != nil {
		caller = tsx.Parent(callback)
	}
	for caller != nil && ast.IsOuterExpression(caller, ast.OEKAll) {
		caller = tsx.Parent(caller)
	}
	var scanned []*ast.Node
	if caller != nil && ast.IsCallExpression(caller) {
		scanned = forEachScan(caller, context.Checker)
	}
	if slices.ContainsFunc(scanned, func(node *ast.Node) bool { return loopNode.Pos() >= node.Pos() && loopNode.End() <= node.End() }) {
		return
	}
	reportLayoutThrashing(loopNode, repeatedParts(loopNode), context)
}

// The condition and incrementor run on every iteration too; `for...of` and `for...in` evaluate their expression once.
// The body comes first so a read in it stays the reported one.
func repeatedParts(loopNode loopStatement) []*ast.Node {
	if ast.IsWhileStatement(loopNode) || ast.IsDoStatement(loopNode) {
		return []*ast.Node{loopNode.Statement(), loopNode.Expression()}
	}
	if !ast.IsForStatement(loopNode) {
		return []*ast.Node{loopNode.Statement()}
	}
	forStatement := loopNode.AsForStatement()
	parts := []*ast.Node{forStatement.Statement}
	if forStatement.Condition != nil {
		parts = append(parts, forStatement.Condition)
	}
	if forStatement.Incrementor != nil {
		parts = append(parts, forStatement.Incrementor)
	}
	return parts
}

// A function declared in the callback only waits when it is called, so its `await` does not end the prefix.
func hasAwait(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	found := false
	collections.WalkSkippingFunctions(node, func(inner *ast.Node) {
		found = found || ast.IsAwaitExpression(inner) || (ast.IsForOfStatement(inner) && inner.AsForInOrOfStatement().AwaitModifier != nil)
	})
	return found
}

// An async callback runs synchronously up to its first `await`, and `forEach` starts the next element right after,
// so only the statements before the first one that may wait repeat like a loop body.
func synchronousPrefix(body *ast.Node) []*ast.Node {
	if !ast.IsBlock(body) {
		if hasAwait(body) {
			return nil
		}
		return []*ast.Node{body}
	}
	statements := tsx.Statements(body)
	firstWait := slices.IndexFunc(statements, hasAwait)
	if firstWait == -1 {
		return slices.Clone(statements)
	}
	return slices.Clone(statements[:firstWait])
}

// `cards.forEach((card) => ...)` and `grid.querySelectorAll(...).forEach(...)` run their callback once per element,
// just like a loop body. A generator's body never runs, so only plain and async callbacks count. Returns the parts
// of the callback that run per element; nil where the TS returns undefined (or an empty list: no caller tells them
// apart).
func forEachScan(call *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "forEach" {
		return nil
	}
	callArguments := tsx.Arguments(call)
	if len(callArguments) == 0 {
		return nil
	}
	callback := ast.SkipOuterExpressions(callArguments[0], ast.OEKAll)
	if !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return nil
	}
	if ast.IsFunctionExpression(callback) && callback.AsFunctionExpression().AsteriskToken != nil {
		return nil
	}
	receiverType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(tsx.Unreparse(callee.Expression())))
	receiverName := ""
	if symbol := receiverType.Symbol(); symbol != nil {
		receiverName = symbol.Name
	}
	if !elementIterables.Has(receiverName) {
		return nil
	}
	isAsync := false
	if modifiers := callback.Modifiers(); modifiers != nil {
		isAsync = hasModifierKind(modifiers.Nodes, ast.KindAsyncKeyword)
	}
	if isAsync {
		return synchronousPrefix(callback.Body())
	}
	return []*ast.Node{callback.Body()}
}

func CheckForEachLayoutThrashing(call *ast.Node, context *rule.Context) {
	// `(card) => () => { ... }` only returns a function, and a function declared in the body only runs when called.
	var scanned []*ast.Node
	for _, node := range forEachScan(call, context.Checker) {
		if !ast.IsFunctionLike(ast.SkipOuterExpressions(node, ast.OEKAll)) {
			scanned = append(scanned, node)
		}
	}
	if len(scanned) > 0 {
		reportLayoutThrashing(call, scanned, context)
	}
}

func reportLayoutThrashing(loopNode *ast.Node, body []*ast.Node, context *rule.Context) {
	var layoutRead *ast.Node
	domWrite := false
	for _, part := range body {
		collections.WalkSkippingFunctions(part, func(node *ast.Node) {
			if layoutRead == nil {
				layoutRead = layoutReadOf(node, context.Checker)
			}
			if !domWrite {
				domWrite = isDomWrite(node, context.Checker)
			}
		})
	}
	if layoutRead == nil || !domWrite {
		return
	}
	measuredProbe := isMeasuredTextBinaryProbe(loopNode, layoutRead, context.Checker)
	message := "Reading `" + context.NodeText(layoutRead) + "` in a loop that changes DOM styles or classes can trigger synchronous reflows. Batch independent measurements before style writes."
	reason := ""
	if measuredProbe {
		message = "Measuring candidate prefixes during a binary text search can force synchronous layout."
		reason = "In this binary search, each layout measurement selects the next text prefix. Review whether an off-DOM metric can preserve the same result."
	}
	var proof *rule.Object
	if measuresAfterPositioning(loopNode, layoutRead, context.Checker) {
		proof = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.PerElementMeasurement)
		message = "Reading dimensions immediately after changing each element's layout style can force repeated reflows. Batch independent measurements before style writes."
	}
	context.Report(layoutRead, "dom-layout-thrashing", message, reason, proof)
}

// handlerKind says what resolveHandler found: nothing, a handler already wrapped in a debounce/throttle call, or a
// function.
type handlerKind int

const (
	handlerUnresolved handlerKind = iota
	handlerWrapped
	handlerFunction
)

// The function a handler expression runs, 'wrapped' when it is already a debounce/throttle call,
// else undefined.
func resolveHandler(handler *ast.Node, typeChecker *checker.Checker) (function *ast.Node, kind handlerKind) {
	target := ast.SkipOuterExpressions(handler, ast.OEKAll)
	if ast.IsArrowFunction(target) || ast.IsFunctionExpression(target) {
		return target, handlerFunction
	}
	if ast.IsCallExpression(target) {
		return nil, handlerWrapped
	}
	if ast.IsPropertyAccessExpression(target) {
		return resolveMemberHandler(target, typeChecker)
	}
	if !ast.IsIdentifier(target) {
		return nil, handlerUnresolved
	}
	initializer := perfanalysis.InitializerOf(target, typeChecker)
	if initializer != nil {
		if ast.IsCallExpression(initializer) {
			return nil, handlerWrapped
		}
		return functionOrUndefined(initializer)
	}
	symbol := perfanalysis.ResolvedSymbol(target, typeChecker)
	if symbol == nil {
		return nil, handlerUnresolved
	}
	return functionOrUndefined(symbol.ValueDeclaration)
}

func functionOrUndefined(node *ast.Node) (*ast.Node, handlerKind) {
	if coresyntaxast.IsFunctionWithBody(node) {
		return node, handlerFunction
	}
	return nil, handlerUnresolved
}

func handlerSchedulesWork(handler *ast.Node, typeChecker *checker.Checker) bool {
	schedules := false
	collections.WalkAll(handler.Body(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		name, hasName := collections.CalleeName(node)
		if hasName && schedulingCalls.Has(name) && collections.IsBrowserGlobal(node.Expression(), typeChecker) {
			schedules = true
		}
	})
	return schedules
}

func handlerMeasuresLayout(parts []*ast.Node, typeChecker *checker.Checker) bool {
	measures := false
	for _, part := range parts {
		collections.WalkAll(part.Body(), func(node *ast.Node) {
			measures = measures || layoutReadOf(node, typeChecker) != nil
		})
	}
	return measures
}

func handlerWritesDom(parts []*ast.Node, typeChecker *checker.Checker) bool {
	writes := false
	for _, part := range parts {
		collections.WalkAll(part.Body(), func(node *ast.Node) {
			writes = writes || isDomWrite(node, typeChecker) || movesOrStylesElement(node, typeChecker)
		})
	}
	return writes
}

func handlerCallsPreventDefault(handler *ast.Node) bool {
	calls := false
	collections.WalkAll(handler.Body(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "preventDefault" {
				calls = true
			}
		}
	})
	return calls
}

const passiveScrollReason = "Runs a passive scroll/resize listener; verify whether throttling or requestAnimationFrame is needed."
const stateOnlyHandlerReason = "Handler only reads geometry to update state without writing to the DOM."
const preventDefaultReason = "Handler calls preventDefault(), so it cannot be passive and throttling would delay cancellation."

// ok=false: nothing to report. Otherwise the contextual reason (the empty string when the finding is a firm
// one).
func unthrottledHandlerReason(handler *ast.Node, kind handlerKind, eventName string, passive bool, typeChecker *checker.Checker) (reason string, ok bool) {
	if kind == handlerWrapped {
		return "", false
	}
	if kind == handlerUnresolved {
		return unknownHandlerReason, true
	}
	// The browser calls the listener but never advances a returned iterator.
	if handler.BodyData().AsteriskToken != nil || handlerSchedulesWork(handler, typeChecker) {
		return "", false
	}
	if blockingTouchEvents.Has(eventName) && handlerCallsPreventDefault(handler) {
		return preventDefaultReason, true
	}
	parts := handlerParts(handler, typeChecker)
	if !handlerMeasuresLayout(parts, typeChecker) {
		return cheapHandlerReason, true
	}
	if !handlerWritesDom(parts, typeChecker) {
		return stateOnlyHandlerReason, true
	}
	if passive {
		return passiveScrollReason, true
	}
	return "", true
}

func checkUnthrottledListener(call, options *ast.Node, eventName string, context *rule.Context) {
	if !highFreqEvents.Has(eventName) {
		return
	}
	once, _ := frontendlifecycle.ObjectOption(options, "once", context.Checker)
	if once != nil && ast.IsIdentifier(once) {
		once = sharedmisc.ConstInitializer(once, context.Checker)
	}
	if once != nil && once.Kind == ast.KindTrueKeyword {
		return
	}
	flag, _ := frontendlifecycle.ObjectOption(options, "passive", context.Checker)
	passive := flag != nil && flag.Kind == ast.KindTrueKeyword
	if blockingTouchEvents.Has(eventName) && passive {
		return
	}
	handler, kind := resolveHandler(tsx.Arguments(call)[1], context.Checker)
	reason, shouldReport := unthrottledHandlerReason(handler, kind, eventName, passive, context.Checker)
	if !shouldReport {
		return
	}
	if passive && reason == cheapHandlerReason {
		return
	}
	advice := "Throttle or debounce the `" + eventName + "` handler (or schedule DOM work inside `requestAnimationFrame`) to avoid jank."
	if reason == preventDefaultReason {
		advice = "Keep the listener non-passive so it can cancel the event. If it does layout work, schedule that work separately."
	} else if blockingTouchEvents.Has(eventName) {
		advice = "Pass `{ passive: true }` so the browser can scroll immediately without waiting for JS, and throttle heavy work with `requestAnimationFrame`."
	}
	var proof *rule.Object
	if reason == "" && listenerMeasuresMatches(handler, context.Checker) {
		proof = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.ListenerGeometrySweep)
	}
	context.Report(
		call,
		"dom-unthrottled-scroll-resize",
		"Attaching an unthrottled `"+eventName+"` listener directly on the main thread can cause frame drops and scroll jank. "+advice,
		reason,
		proof,
	)
}

func insideComponentLifecycle(node *ast.Node, typeChecker *checker.Checker) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if !ast.IsCallExpression(current) {
			continue
		}
		reactName, hasReactName := collections.ImportedName(current.Expression(), typeChecker, collections.REACT_MODULES)
		if hasReactName && collections.REACT_EFFECTS.Has(reactName) {
			return true
		}
		if collections.IsVueImport(current.Expression(), typeChecker, "onMounted") {
			return true
		}
		// node-event-listener-leak reads listeners in Svelte and Solid mount hooks.
		if frontendlifecycle.FrameworkMountHook(current, typeChecker) != nil {
			return true
		}
		if _, hasEffectRune := frontendlifecycle.SvelteEffectRune(current, typeChecker); hasEffectRune {
			return true
		}
	}
	return false
}

func checkListenerCleanup(call, callee, options *ast.Node, eventName string, context *rule.Context) {
	handler := ast.SkipOuterExpressions(tsx.Arguments(call)[1], ast.OEKAll)
	if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
		return
	}
	if !collections.IsGlobalEventTarget(callee.Expression(), context.Checker) || coresyntaxast.EnclosingFunction(call) == nil {
		return
	}
	if frontendlifecycle.ListenerMayRelease(options, context.Checker) || insideComponentLifecycle(call, context.Checker) {
		return
	}
	context.Report(
		call,
		"dom-listener-without-cleanup",
		"`"+context.NodeText(tsx.Unreparse(callee.Expression()))+".addEventListener('"+eventName+"', ...)` uses an inline anonymous function with no `AbortSignal` or `{ once: true }`, so it can never be removed with `removeEventListener`. Pass an `AbortController` `signal` or a named function reference and clean it up on teardown.",
		listenerReason,
		nil,
	)
}

func CheckAddEventListener(call *ast.Node, context *rule.Context) {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "addEventListener" {
		return
	}
	if !collections.DeclaredInDomLibrary(collections.DomSymbolOf(callee, context.Checker)) {
		return
	}
	callArguments := tsx.Arguments(call)
	if len(callArguments) == 0 {
		return
	}
	eventArgument := ast.SkipOuterExpressions(callArguments[0], ast.OEKAll)
	if !ast.IsStringLiteralLike(eventArgument) || len(callArguments) < 2 {
		return
	}
	var options *ast.Node
	if len(callArguments) > 2 {
		options = frontendlifecycle.ListenerOptions(callArguments[2], context.Checker)
	}
	checkUnthrottledListener(call, options, eventArgument.Text(), context)
	checkListenerCleanup(call, callee, options, eventArgument.Text(), context)
}

// --- Bundle size
// ---------------------------------------------------------------------------------------------

var jsxOrTsxFile = jsre.MustCompile(`\.[jt]sx$`, "i")

func isClientModule(context *rule.Context, sourceFile *ast.SourceFile) bool {
	if frontendjsx.IsNextServerComponentRoute(context.FS(), sourceFile) {
		return false
	}
	if jsxOrTsxFile.Test(sourceFile.FileName()) {
		return true
	}
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		if !ast.IsImportDeclaration(statement) {
			return false
		}
		declaration := statement.AsImportDeclaration()
		moduleSpecifier := declaration.ModuleSpecifier
		return ast.IsStringLiteralLike(moduleSpecifier) && clientFrameworkModules.Has(moduleSpecifier.Text()) &&
			!onlyTypeImports(declaration.ImportClause)
	})
}

// { advice, reason } for an import that drags in a heavy barrel; reason is set when the finding is
// contextual. Nil where the TS returns undefined.
func heavyBarrelOf(moduleName string, clause *ast.Node) *heavyBarrel {
	importClause := clause.AsImportClause()
	namedBindings := importClause.NamedBindings
	isNamedOnly := clause.Name() == nil && namedBindings != nil && ast.IsNamedImports(namedBindings)
	if fontawesomeIconPackage.Test(moduleName) {
		isNamespace := namedBindings != nil && ast.IsNamespaceImport(namedBindings)
		if isNamespace {
			return &heavyBarrel{advice: fontawesomeNamespaceAdvice}
		}
		return nil
	}
	if moduleName == muiIconsRoot {
		if isNamedOnly {
			return &heavyBarrel{advice: muiIconsAdvice, reason: muiIconsNamedReason}
		}
		if namedBindings != nil && ast.IsNamespaceImport(namedBindings) {
			return &heavyBarrel{advice: muiIconsAdvice}
		}
		return nil
	}
	advice, isHeavy := heavyClientBarrels[moduleName]
	if !isHeavy {
		return nil
	}
	barrel := &heavyBarrel{advice: advice}
	if moduleName == "lodash" && isNamedOnly {
		barrel.reason = lodashNamedReason
	}
	return barrel
}

func onlyTypeImports(clause *ast.Node) bool {
	if clause == nil {
		return false // A side-effect import still loads the module.
	}
	if clause.IsTypeOnly() {
		return true
	}
	namedBindings := clause.AsImportClause().NamedBindings
	return namedBindings != nil && ast.IsNamedImports(namedBindings) &&
		len(namedBindings.Elements()) > 0 &&
		clause.Name() == nil &&
		!slices.ContainsFunc(namedBindings.Elements(), func(specifier *ast.Node) bool { return !specifier.IsTypeOnly() })
}

func CheckHeavyBarrelImport(node *ast.Node, context *rule.Context) {
	importDeclaration := node.AsImportDeclaration()
	clause := importDeclaration.ImportClause
	if clause == nil || onlyTypeImports(clause) || !ast.IsStringLiteralLike(importDeclaration.ModuleSpecifier) {
		return
	}
	moduleName := importDeclaration.ModuleSpecifier.Text()
	barrel := heavyBarrelOf(moduleName, clause)
	if barrel == nil || !isClientModule(context, ast.GetSourceFileOfNode(node)) {
		return
	}
	subpaths := proveBarrelSubpaths(context, node, context.Program.Options)
	var details *rule.Object
	if subpaths != nil {
		details = rule.NewObject().Set("barrelPreview", rule.NewObject().
			Set("before", context.NodeText(node)).
			Set("subpaths", subpaths))
	}
	context.Report(
		node,
		"frontend-barrel-heavy-import",
		"Importing the root of `"+moduleName+"` pulls a large module graph into the client bundle and defeats tree-shaking. "+barrel.advice,
		barrel.reason,
		details,
	)
}
