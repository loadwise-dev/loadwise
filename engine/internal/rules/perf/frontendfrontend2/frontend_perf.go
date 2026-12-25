// Frontend performance rules covering React, Angular and Vue:
// - react-missing-cleanup
// - react-index-as-key
// - react-fetch-in-effect-no-abort
// - react-inline-object-in-jsx-prop
// - angular-subscribe-without-cleanup
// - angular-default-change-detection
// - vue-watch-missing-cleanup
// - vue-v-for-missing-key
// Also react-component-defined-in-component, angular-ngfor-missing-trackby, angular-template-method-call,
// frontend-render-blocking-script, react-unthrottled-input-fetch, and the Angular, Lit, Solid and Svelte cleanup rules.
// Every rule rests on where a name comes from (its import), never on the name alone.
package frontendfrontend2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendfrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendjsx"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const fetchStaticDepsReason = "With an empty dependency array the request runs once per mount, so only an unmount before the response matters."
const indexKeyReason = "Index keys are fine for lists that never reorder, insert, or delete items."
const inlineObjectReason = "Matters only when the memoised child re-renders often enough for the extra renders to show."
const onPushReason = "OnPush skips checks for @Input objects that are mutated in place, so confirm the inputs are immutable or signal-driven first; zoneless apps do not need it."

// nodeText is `node.getText()`, with the source file read from the node.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// skipOuterExpressions is ts.skipOuterExpressions(node); nil stays nil, as in `argument && ts.skipOuterExpressions(argument)`.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return callsyntax.SkipOuterExpressions(node)
}

// propertyNameIs is `propertyName(property) === name`.
func propertyNameIs(property *ast.Node, name string) bool {
	found, ok := perfanalysis.PropertyName(property)
	return ok && found == name
}

// --- React
// ---------------------------------------------------------------------------------------------------

func cleanupInvalidatesFetch(cleanup *frontendlifecycle.EffectCleanup, call *ast.Node, typeChecker *checker.Checker) bool {
	// The stale-response flag belongs to this request only if its promise chain reads that flag, or, when the
	// response is awaited, the rest of the awaiting function does.
	chain := call
	for {
		parent := tsx.Parent(chain)
		if ast.IsPropertyAccessExpression(parent) &&
			tsx.Unreparse(parent.Expression()) == chain &&
			ast.IsCallExpression(tsx.Parent(parent)) {
			chain = tsx.Parent(parent)
			continue
		}
		// `await tryCatch(fetch(url))`: a wrapper that hands the promise back is still the same request.
		wrapper := tsx.Parent(sharedmisc.OutermostExpression(chain))
		if !ast.IsCallExpression(wrapper) || !ast.IsAwaitExpression(tsx.Parent(sharedmisc.OutermostExpression(wrapper))) {
			break
		}
		passed := sharedmisc.OutermostExpression(chain)
		if !ast.IsExpression(passed) || !slices.Contains(tsx.Arguments(wrapper), passed) {
			break
		}
		chain = wrapper
	}
	awaitedBy := tsx.Parent(sharedmisc.OutermostExpression(chain))
	var awaitingFunction *ast.Node
	if ast.IsAwaitExpression(awaitedBy) {
		awaitingFunction = coresyntaxast.EnclosingFunction(awaitedBy)
	}
	continuation := chain
	continuationStart := chain.Pos()
	if awaitingFunction != nil {
		continuation = awaitingFunction
		continuationStart = awaitedBy.End()
	}
	return frontendlifecycle.EffectDisposes(cleanup, call, typeChecker, func(expression *ast.Node) bool {
		if !ast.IsBinaryExpression(expression) {
			return false
		}
		binary := expression.AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindEqualsToken ||
			!ast.IsIdentifier(binary.Left) ||
			!(binary.Right.Kind == ast.KindFalseKeyword || binary.Right.Kind == ast.KindTrueKeyword) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(binary.Left)
		if symbol == nil {
			return false
		}
		read := false
		collections.WalkAll(continuation, func(node *ast.Node) {
			if node.Pos() >= continuationStart && ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == symbol {
				read = true
			}
		})
		return read
	})
}

// An options variable is read through its const initializer; one whose object cannot be seen, such as a
// parameter, may carry a signal.
func passesSignal(fetchCall *ast.Node, typeChecker *checker.Checker) bool {
	argument := skipOuterExpressions(astkit.RawArgument(fetchCall, 1))
	if argument != nil && ast.IsIdentifier(argument) && !coresyntaxast.IsUnshadowedGlobal(argument, "undefined", typeChecker) {
		options := perfanalysis.InitializerOf(argument, typeChecker)
		return options == nil || !ast.IsObjectLiteralExpression(options) || hasSignalProperty(options)
	}
	return argument != nil && ast.IsObjectLiteralExpression(argument) && hasSignalProperty(argument)
}

func hasSignalProperty(options *ast.Node) bool {
	return slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool { return propertyNameIs(property, "signal") })
}

func hasNonEmptyDependencies(effectCall *ast.Node) bool {
	dependencies := skipOuterExpressions(astkit.RawArgument(effectCall, 1))
	if dependencies == nil {
		return true
	}
	return !ast.IsArrayLiteralExpression(dependencies) || len(dependencies.Elements()) > 0
}

const mutationReason = "A mutating request writes data; aborting it on cleanup would cancel the write itself, so only its follow-up state updates need guarding."

var oneShotPageEvents = jskit.NewSet("load", "DOMContentLoaded")

var mutatingMethod = jsre.MustCompile(`^(?:POST|PUT|PATCH|DELETE)$`, "i")

func isMutatingRequest(fetchCall *ast.Node) bool {
	options := skipOuterExpressions(astkit.RawArgument(fetchCall, 1))
	return options != nil &&
		ast.IsObjectLiteralExpression(options) &&
		slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
			return ast.IsPropertyAssignment(property) &&
				propertyNameIs(property, "method") &&
				ast.IsStringLiteralLike(property.Initializer()) &&
				mutatingMethod.Test(property.Initializer().Text())
		})
}

func isFireAndForgetMutation(fetchCall *ast.Node) bool {
	options := skipOuterExpressions(astkit.RawArgument(fetchCall, 1))
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	isMutation := slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
		return ast.IsPropertyAssignment(property) &&
			propertyNameIs(property, "method") &&
			ast.IsStringLiteralLike(property.Initializer()) &&
			mutatingMethod.Test(property.Initializer().Text())
	})
	if !isMutation {
		return false
	}
	parent := tsx.Parent(fetchCall)
	if ast.IsVoidExpression(parent) || ast.IsExpressionStatement(parent) {
		return true
	}
	if ast.IsPropertyAccessExpression(parent) &&
		parent.Name().Text() == "catch" &&
		ast.IsCallExpression(tsx.Parent(parent)) &&
		ast.IsExpressionStatement(tsx.Parent(tsx.Parent(parent))) {
		return true
	}
	return false
}

// `window.addEventListener('load', ...)` in a mount-only effect: the page event fires once, so the listener
// cannot pile up. "" is the TS undefined.
func oneShotPageEventReason(node *ast.Node, effectCall *ast.Node) string {
	dependencies := skipOuterExpressions(astkit.RawArgument(effectCall, 1))
	if dependencies == nil || !ast.IsArrayLiteralExpression(dependencies) || len(dependencies.Elements()) > 0 {
		return ""
	}
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		return ""
	}
	event := astkit.RawArgument(node, 0)
	if tsx.Unreparse(node.Expression()).Name().Text() != "addEventListener" || event == nil || !ast.IsStringLiteralLike(event) {
		return ""
	}
	if oneShotPageEvents.Has(event.Text()) {
		return "The `" + event.Text() + "` event fires once per page and this effect runs once per mount, so the listener cannot accumulate."
	}
	return ""
}

func checkReactEffect(call *ast.Node, context *rule.Context) {
	effect := collections.EffectCallback(call, context.Checker)
	if effect == nil {
		return
	}
	cleanup := frontendlifecycle.EffectCleanupEffectCleanup(effect.Body)
	collections.WalkSkippingFunctions(effect.Body, func(node *ast.Node) {
		leak := frontendlifecycle.LeakOfNode(node, context.Checker)
		if leak == nil ||
			frontendlifecycle.EffectDisposes(cleanup, node, context.Checker, func(release *ast.Node) bool {
				return frontendlifecycle.Releases(node, leak.Release, release, context.Checker)
			}) {
			return
		}
		release := newEffectRelease(effect.Body, node, leak, context.Checker)
		cleanupResult := release.byReturnedCleanup()
		if cleanupResult == releasesResource {
			return
		}
		reason := leak.Reason
		if reason == "" {
			reason = oneShotPageEventReason(node, call)
		}
		if reason == "" && cleanupResult == unseenCleanup {
			reason = unseenCleanupReason
		}
		var proof *rule.Object
		// An effect that runs once per mount piles nothing up in a component that mounts once.
		if reason == "" && (mayRepeat(call, context.Checker) || release.cleansUpSomethingElse()) {
			proof = frontendjsx.LeakProof(node, leak, context)
		}
		context.Report(
			node,
			"react-missing-cleanup",
			"`"+effect.Hook+"` allocates `"+leak.Label+"` without matching teardown. Return a cleanup callback that disposes this resource.",
			reason,
			proof,
		)
	})
	collections.WalkAll(effect.Body, func(node *ast.Node) {
		if !ast.IsCallExpression(node) ||
			!ast.IsIdentifier(tsx.Unreparse(node.Expression())) ||
			tsx.Unreparse(node.Expression()).Text() != "fetch" ||
			!collections.IsBrowserGlobal(tsx.Unreparse(node.Expression()), context.Checker) ||
			passesSignal(node, context.Checker) ||
			cleanupInvalidatesFetch(cleanup, node, context.Checker) {
			return
		}
		reportFetch(node, call, effect.Hook, context)
	})
}

func reportFetch(fetchCall *ast.Node, call *ast.Node, hook string, context *rule.Context) {
	reason := ""
	switch {
	case isFireAndForgetMutation(fetchCall):
		reason = "Fire-and-forget mutating request whose response is unused."
	case isMutatingRequest(fetchCall):
		reason = mutationReason
	case hasNonEmptyDependencies(call):
		reason = ""
	default:
		reason = fetchStaticDepsReason
	}
	context.Report(
		fetchCall,
		"react-fetch-in-effect-no-abort",
		"`fetch()` inside `"+hook+"` has no `AbortController` cleanup, so fast navigation or dependency changes can trigger race conditions and stale state updates. Pass `signal: controller.signal` and call `controller.abort()` in the cleanup function.",
		reason,
		nil,
	)
}

func mapCallback(call *ast.Node) *ast.Node {
	callback := skipOuterExpressions(astkit.RawArgument(call, 0))
	if callback != nil && (ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return callback
	}
	return nil
}

// A list written out in the source never changes order, so index keys or missing keys cost nothing
// there.
func isStaticList(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	receiver := callee.Expression()
	target := skipOuterExpressions(receiver)
	if ast.IsArrayLiteralExpression(target) {
		return true
	}
	var initializer *ast.Node
	if ast.IsIdentifier(target) {
		initializer = perfanalysis.InitializerOf(target, typeChecker)
	}
	return initializer != nil && ast.IsArrayLiteralExpression(skipOuterExpressions(initializer))
}

func jsxAttributesOf(element *ast.Node) []*ast.Node {
	if ast.IsJsxSelfClosingElement(element) {
		return element.Attributes().Properties()
	}
	if ast.IsJsxElement(element) {
		return element.AsJsxElement().OpeningElement.Attributes().Properties()
	}
	return nil
}

func indexKeyAttribute(element *ast.Node, indexName string, typeChecker *checker.Checker) *ast.Node {
	for _, attribute := range jsxAttributesOf(element) {
		if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != "key" {
			continue
		}
		value := attribute.Initializer()
		var expression *ast.Node
		if value != nil && ast.IsJsxExpression(value) && value.Expression() != nil {
			expression = skipOuterExpressions(value.Expression())
		}
		if expression != nil && isIndexDerived(expression, indexName, typeChecker) {
			return attribute
		}
	}
	return nil
}

// `i`, a template literal like row-${i}, `'row-' + i`, `String(i)` or `i.toString()`: a key that changes with the position alone.
func isIndexDerived(expression *ast.Node, indexName string, typeChecker *checker.Checker) bool {
	target := skipOuterExpressions(expression)
	if ast.IsIdentifier(target) {
		return target.Text() == indexName
	}
	if ast.IsTemplateExpression(target) {
		for _, span := range target.AsTemplateExpression().TemplateSpans.Nodes {
			if !isIndexDerived(span.Expression(), indexName, typeChecker) {
				return false
			}
		}
		return true
	}
	if ast.IsBinaryExpression(target) && target.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		parts := []*ast.Node{skipOuterExpressions(target.AsBinaryExpression().Left), skipOuterExpressions(target.AsBinaryExpression().Right)}
		var literal *ast.Node
		for _, part := range parts {
			if ast.IsStringLiteralLike(part) {
				literal = part
				break
			}
		}
		var other *ast.Node
		for _, part := range parts {
			if part != literal {
				other = part
				break
			}
		}
		return literal != nil && other != nil && isIndexDerived(other, indexName, typeChecker)
	}
	if !ast.IsCallExpression(target) {
		return false
	}
	callee := skipOuterExpressions(target.Expression())
	arguments := tsx.Arguments(target)
	if coresyntaxast.IsUnshadowedGlobal(callee, "String", typeChecker) && len(arguments) == 1 {
		return isIndexDerived(arguments[0], indexName, typeChecker)
	}
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "toString" &&
		len(arguments) == 0 &&
		isIndexDerived(callee.Expression(), indexName, typeChecker)
}

func checkReactIndexKey(call *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "map" {
		return
	}
	callback := mapCallback(call)
	if callback == nil {
		return
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) < 2 {
		return
	}
	indexParameter := parameters[1].Name()
	if indexParameter == nil || !ast.IsIdentifier(indexParameter) {
		return
	}
	attributes := []*ast.Node{}
	for _, item := range frontendlifecycle.ReturnedExpressions(callback) {
		attribute := indexKeyAttribute(item, indexParameter.Text(), context.Checker)
		if attribute != nil {
			attributes = append(attributes, attribute)
		}
	}
	if len(attributes) == 0 {
		return
	}
	if !collections.IsArrayValue(callee.Expression(), context.Checker) || isStaticList(call, context.Checker) {
		return
	}
	for _, attribute := range attributes {
		context.Report(
			attribute,
			"react-index-as-key",
			"Using the array index `"+indexParameter.Text()+"` as a React JSX `key` breaks reconciliation and component state when items are inserted, deleted, or reordered. Use a stable unique identifier from the item instead.",
			indexKeyReason,
			nil,
		)
	}
}

// A fresh object only defeats React.memo when the child is memoised, so the tag must resolve to a
// memo() call. A custom comparator may ignore the prop, so memo() with one does not count;
// `undefined` in its place keeps the default shallow comparison.
func isMemoComponent(tagName *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(tagName) {
		return false
	}
	initializer := perfanalysis.InitializerOf(tagName, typeChecker)
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	comparator := skipOuterExpressions(astkit.RawArgument(initializer, 1))
	if !(comparator == nil || coresyntaxast.IsUnshadowedGlobal(comparator, "undefined", typeChecker)) {
		return false
	}
	name, ok := collections.ImportedName(initializer.Expression(), typeChecker, collections.REACT_MODULES)
	return ok && name == "memo"
}

func checkInlineObjectProps(element *ast.Node, context *rule.Context) {
	tagName := element.TagName()
	// JSX outside any function, such as a module-scope element, is created once, not on every render.
	if tsx.FindAncestor(element, ast.IsFunctionLike) == nil {
		return
	}
	if !ast.IsIdentifier(tagName) || !isMemoComponent(tagName, context.Checker) {
		return
	}
	for _, attribute := range element.Attributes().Properties() {
		var expression *ast.Node
		if ast.IsJsxAttribute(attribute) {
			value := attribute.Initializer()
			if value != nil && ast.IsJsxExpression(value) && value.Expression() != nil {
				expression = skipOuterExpressions(value.Expression())
			}
		}
		var literal *inlineLiteral
		if expression != nil {
			literal = inlineLiteralKind(expression)
		}
		if literal == nil {
			continue
		}
		context.Report(
			attribute,
			"react-inline-object-in-jsx-prop",
			"Passing an inline "+literal.label+" to `<"+tagName.Text()+" "+context.NodeText(attribute.Name())+"={"+literal.shape+"}>` creates a new reference on every render, defeating the `memo()` wrapper of the child. "+literal.advice,
			inlineObjectReason,
			nil,
		)
	}
}

type inlineLiteral struct {
	label  string
	shape  string
	advice string
}

// Object and array literals and inline functions are all new references on every render.
func inlineLiteralKind(expression *ast.Node) *inlineLiteral {
	if ast.IsObjectLiteralExpression(expression) {
		return &inlineLiteral{
			label:  "object literal",
			shape:  "{ ... }",
			advice: "Hoist static objects to module scope or memoise with `useMemo`.",
		}
	}
	if ast.IsArrayLiteralExpression(expression) {
		return &inlineLiteral{
			label:  "array literal",
			shape:  "[ ... ]",
			advice: "Hoist static arrays to module scope or memoise with `useMemo`.",
		}
	}
	if ast.IsArrowFunction(expression) || ast.IsFunctionExpression(expression) {
		return &inlineLiteral{
			label:  "function",
			shape:  "() => ...",
			advice: "Wrap the callback in `useCallback` or hoist it out of the component.",
		}
	}
	return nil
}

// --- Angular
// -------------------------------------------------------------------------------------------------

func isAngularComponentOrDirective(classNode *ast.Node, typeChecker *checker.Checker) bool {
	for _, decorator := range classNode.Decorators() {
		if !ast.IsCallExpression(decorator.Expression()) {
			continue
		}
		name, ok := collections.ImportedName(decorator.Expression().Expression(), typeChecker, collections.ANGULAR_MODULES)
		if ok && (name == "Component" || name == "Directive") {
			return true
		}
	}
	return false
}

// angularComponent is `{ decorator, metadata }`.
type angularComponent struct {
	decorator *ast.Node
	metadata  *ast.Node
}

func componentMetadata(classNode *ast.Node, typeChecker *checker.Checker) *angularComponent {
	for _, decorator := range classNode.Decorators() {
		call := decorator.Expression()
		if !ast.IsCallExpression(call) {
			continue
		}
		if name, ok := collections.ImportedName(call.Expression(), typeChecker, collections.ANGULAR_MODULES); !ok || name != "Component" {
			continue
		}
		metadata := skipOuterExpressions(astkit.RawArgument(call, 0))
		if metadata != nil && ast.IsObjectLiteralExpression(metadata) {
			return &angularComponent{decorator: decorator, metadata: metadata}
		}
	}
	return nil
}

func checkAngularChangeDetection(classNode *ast.Node, context *rule.Context) {
	component := componentMetadata(classNode, context.Checker)
	if component == nil {
		return
	}
	if slices.ContainsFunc(component.metadata.Properties(), func(property *ast.Node) bool { return propertyNameIs(property, "changeDetection") }) {
		return
	}
	if frontendfrontend.InZonelessAngularApp(ast.GetSourceFileOfNode(classNode), context) {
		return
	}
	context.Report(
		component.decorator,
		"angular-default-change-detection",
		"This Angular `@Component` uses the default change detection strategy, re-checking the entire component subtree on every browser event. Set `changeDetection: ChangeDetectionStrategy.OnPush` where inputs are immutable or driven by observables/signals.",
		onPushReason,
		nil,
	)
}

func checkAngularClass(classNode *ast.Node, context *rule.Context) {
	if !ast.CanHaveDecorators(classNode) || len(classNode.Decorators()) == 0 {
		return
	}
	checkAngularChangeDetection(classNode, context)
	component := componentMetadata(classNode, context.Checker)
	if component != nil {
		template := frontendfrontend.ComponentExternalTemplate(context.FS(), component.metadata)
		frontendfrontend.CheckNgForTrackBy(component.metadata, template, context)
		checkForTrackIndex(component.metadata, template, context)
		checkTemplateMethodCalls(classNode, component.metadata, template, context)
	}
	if !isAngularComponentOrDirective(classNode, context.Checker) {
		return
	}
	frontendjsx.CheckAngularLifecycleCleanup(classNode, context)
	teardown := frontendlifecycle.AngularTeardownAngularTeardown(classNode, context.Checker)
	collections.WalkAll(classNode, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		field, ok := frontendlifecycle.SubscriptionField(node, teardown)
		if ok && field != "" && teardown.Subscriptions.Has(field) {
			return
		}
		kind, unmanaged := frontendlifecycle.UnmanagedSubscription(node, context.Checker, teardown)
		if !unmanaged {
			return
		}
		reason := ""
		if kind == frontendlifecycle.SubscriptionKindUnknown {
			reason = frontendlifecycle.SUBSCRIBE_MAY_COMPLETE_REASON
		}
		context.Report(
			node,
			"angular-subscribe-without-cleanup",
			"This RxJS `.subscribe()` inside an Angular component/directive can outlive the component. Prefer the `async` pipe, `toSignal()`, or place `takeUntilDestroyed()` after operators that create inner subscriptions.",
			reason,
			nil,
		)
	})
}

func hasKeyProperty(propsArgument *ast.Node) bool {
	props := skipOuterExpressions(propsArgument)
	if !ast.IsObjectLiteralExpression(props) {
		return false
	}
	return slices.ContainsFunc(props.Properties(), func(property *ast.Node) bool {
		return ast.IsSpreadAssignment(property) || propertyNameIs(property, "key")
	})
}

// A props argument that is a variable could hold a key, so only a missing or literal props object
// counts.
func lacksKnownKey(hCall *ast.Node, typeChecker *checker.Checker) bool {
	propsArgument := astkit.RawArgument(hCall, 1)
	if propsArgument == nil {
		return true
	}
	props := skipOuterExpressions(propsArgument)
	isReference := ast.IsIdentifier(props) || ast.IsCallExpression(props) || ast.IsPropertyAccessExpression(props)
	if isReference {
		return isChildrenArgument(props, typeChecker)
	}
	return !hasKeyProperty(propsArgument)
}

// `h('li', row)` passes text or an array as the second argument, which Vue reads as children rather
// than props.
func isChildrenArgument(expression *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(expression))
	return typ.Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) != 0 || typeChecker.IsArrayType(typ)
}

func checkVueListKey(call *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "map" {
		return
	}
	callback := mapCallback(call)
	if callback == nil {
		return
	}
	calls := []*ast.Node{}
	for _, node := range frontendlifecycle.ReturnedExpressions(callback) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	}
	if len(calls) == 0 {
		return
	}
	if !collections.IsArrayValue(callee.Expression(), context.Checker) || isStaticList(call, context.Checker) {
		return
	}
	for _, item := range calls {
		if !collections.IsVueImport(item.Expression(), context.Checker, "h") {
			continue
		}
		if !lacksKnownKey(item, context.Checker) {
			continue
		}
		context.Report(
			item,
			"vue-v-for-missing-key",
			"Vue `h()` render list item is missing a stable `key` prop, forcing inefficient DOM patching when list items change. Pass `{ key: item.id }` in the props object.",
			"",
			nil,
		)
	}
}

func checkCall(call *ast.Node, context *rule.Context) {
	checkReactEffect(call, context)
	checkReactIndexKey(call, context)
	frontendjsx.CheckVueMounted(call, context)
	frontendjsx.CheckVueOptionsMounted(call, context)
	checkVueListKey(call, context)
	frontendjsx.CheckMountHookCleanup(call, context)
	frontendfrontend.CheckAddEventListener(call, context)
	frontendfrontend.CheckForEachLayoutThrashing(call, context)
}

// CheckFrontendNode is checkFrontendNode.
func CheckFrontendNode(node *ast.Node, context *rule.Context) {
	if ast.IsImportDeclaration(node) {
		frontendfrontend.CheckHeavyBarrelImport(node, context)
	} else if ast.IsCallExpression(node) {
		checkCall(node, context)
	} else if ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node) {
		checkInlineObjectProps(node, context)
		frontendjsx.CheckJsxElement(node, context)
		evidencefrontendseo.CheckNavigationWithoutLink(node, context)
	} else if ast.IsClassDeclaration(node) {
		checkAngularClass(node, context)
		frontendjsx.CheckLitLifecycleCleanup(node, context)
	} else if frontendfrontend.IsFunctionNode(node) {
		frontendfrontend.CheckComponentInComponent(node, context)
	} else if frontendfrontend.IsLoop(node) {
		frontendfrontend.CheckLayoutThrashing(node, context)
	}
}

// CheckFrontendFile is checkFrontendFile: called once per source file; every rule needs `context.checker` and
// `context.report`.
func CheckFrontendFile(sourceFile *ast.SourceFile, context *rule.Context) {
	if requestnode.IsTestSource(context.FS(), sourceFile.FileName()) {
		return
	}
	collections.WalkAll(sourceFile.AsNode(), func(node *ast.Node) { CheckFrontendNode(node, context) })
}
