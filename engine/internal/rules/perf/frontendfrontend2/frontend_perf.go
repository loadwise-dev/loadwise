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
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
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

func fetchArgument(call *ast.Node, index int, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(astkit.RawArgument(call, index))
	if value != nil && ast.IsIdentifier(value) {
		if initializer := perfanalysis.InitializerOf(value, typeChecker); initializer != nil {
			return initializer
		}
	}
	return value
}

func requestInput(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	request := fetchArgument(call, 0, typeChecker)
	if request == nil || !ast.IsNewExpression(request) || !ast.IsIdentifier(request.Expression()) ||
		request.Expression().Text() != "Request" || !collections.IsBrowserGlobal(request.Expression(), typeChecker) {
		return nil
	}
	return request
}

func fetchOption(options *ast.Node, key string, typeChecker *checker.Checker) (*ast.Node, bool) {
	value, known := frontendlifecycle.ObjectOption(options, key, typeChecker)
	// Follow earlier const aliases, including the values of shorthand properties.
	for value != nil && ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil || initializer.End() > value.Pos() {
			break
		}
		value = initializer
	}
	return value, known
}

// Each Request inherits its input's options unless its own init overrides them.
// For signal, null resets the inherited value and undefined leaves it intact.
func fetchOptions(fetchCall *ast.Node, typeChecker *checker.Checker) (mayHaveSignal, mutating bool) {
	seen := map[*ast.Node]bool{}
	signalSet, methodSet := false, false
	for call := fetchCall; call != nil && !seen[call]; call = requestInput(call, typeChecker) {
		seen[call] = true
		options := fetchArgument(call, 1, typeChecker)
		if frontendlifecycle.OptionAbsent(options, typeChecker) {
			continue
		}
		if !signalSet {
			signal, known := fetchOption(options, "signal", typeChecker)
			if !known || !frontendlifecycle.OptionAbsent(signal, typeChecker) {
				return true, false
			}
			signalSet = signal != nil && signal.Kind == ast.KindNullKeyword
		}
		if !methodSet {
			method, _ := fetchOption(options, "method", typeChecker)
			if method != nil && ast.IsStringLiteralLike(method) {
				mutating = mutatingMethod.Test(method.Text())
				methodSet = true
			}
		}
		if signalSet && methodSet {
			break
		}
	}
	return false, mutating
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

func ignoresResponse(fetchCall *ast.Node) bool {
	parent := tsx.Parent(sharedmisc.OutermostExpression(fetchCall))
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
			if proof == nil && leak.Release == "removeEventListener" {
				if returns, always := release.returnsAfterStart(); always && len(returns) == 1 {
					proof = frontendjsx.WrongListenerTargetProof(node, returns[0], context)
				}
			}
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
			!collections.IsBrowserGlobal(tsx.Unreparse(node.Expression()), context.Checker) {
			return
		}
		mayHaveSignal, mutating := fetchOptions(node, context.Checker)
		if !mayHaveSignal && !cleanupInvalidatesFetch(cleanup, node, context.Checker) {
			reportFetch(node, call, effect.Hook, mutating, context)
		}
	})
}

func reportFetch(fetchCall *ast.Node, call *ast.Node, hook string, mutating bool, context *rule.Context) {
	reason := ""
	switch {
	case mutating && ignoresResponse(fetchCall):
		reason = "Fire-and-forget mutating request whose response is unused."
	case mutating:
		reason = mutationReason
	case hasNonEmptyDependencies(call):
		reason = ""
	default:
		reason = fetchStaticDepsReason
	}
	message := "`fetch()` inside `" + hook + "` has no `AbortController` cleanup, so fast navigation or dependency changes can trigger race conditions and stale state updates. Pass `signal: controller.signal` and call `controller.abort()` in the cleanup function."
	if mutating {
		message = "This `fetch()` inside `" + hook + "` can write data. Check whether the write should run again when dependencies change, and guard any state updates against stale responses."
	}
	var proof *rule.Object
	if reason == "" && staleFetchResult(fetchCall, call, context.Checker) {
		message = "An older request can finish after a newer one and overwrite its state. In effect cleanup, invalidate the previous result and abort its request. Ignore stale results and abort errors before updating state."
		proof = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.StaleFetchResult)
	}
	context.Report(fetchCall, "react-fetch-in-effect-no-abort", message, reason, proof)
}

func mapCallback(call *ast.Node) *ast.Node {
	callback := skipOuterExpressions(astkit.RawArgument(call, 0))
	if callback != nil && (ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return callback
	}
	return nil
}

var listMutators = jskit.NewSet("copyWithin", "fill", "pop", "push", "reverse", "shift", "sort", "splice", "unshift")

type listWrites map[*ast.Node]int

type listUse struct {
	root       *ast.Node
	contextual bool
}

var listMutationPositions = rule.NewKey[map[listUse]listWrites]("frontendfrontend2.first-list-mutation")

func (writes listWrites) record(node *ast.Node, typeChecker *checker.Checker) {
	owner := nearestFunction(node)
	first, known := writes[owner]
	if !known || node.Pos() < first {
		writes[owner] = node.Pos()
	}
	// Follow each helper once, including in mutually recursive functions.
	if !known && owner != nil {
		writes.recordCalls(owner, typeChecker)
	}
}

func (writes listWrites) recordInvocation(expression *ast.Node, typeChecker *checker.Checker) {
	callee := sharedmisc.OutermostExpression(expression)
	call := tsx.Parent(callee)
	if !ast.IsCallExpression(call) {
		return
	}
	if tsx.Unreparse(call.Expression()) == callee || astkit.RawArgument(call, 0) == callee && collections.IsStandardCallback(call, typeChecker) {
		writes.record(call, typeChecker)
	}
}

// Declaring a helper does not run its writes. Count direct invocations at
// their call sites, and retain the original write for maps inside the helper.
func (writes listWrites) recordCalls(owner *ast.Node, typeChecker *checker.Checker) {
	// Calling a generator only creates the iterator.
	if (ast.IsFunctionDeclaration(owner) || ast.IsFunctionExpression(owner)) && owner.BodyData().AsteriskToken != nil {
		return
	}
	var name *ast.Node
	if ast.IsFunctionDeclaration(owner) {
		name = owner.Name()
	} else if ast.IsArrowFunction(owner) || ast.IsFunctionExpression(owner) {
		writes.recordInvocation(owner, typeChecker)
		parent := tsx.Parent(sharedmisc.OutermostExpression(owner))
		if ast.IsVariableDeclaration(parent) && coresyntaxast.IsConstDeclaration(parent) {
			name = parent.Name()
		}
	}
	if name == nil || !ast.IsIdentifier(name) {
		return
	}
	for _, reference := range coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), typeChecker) {
		writes.recordInvocation(reference, typeChecker)
	}
}

func listChangedBeforeUse(target, source *ast.Node, typeChecker *checker.Checker, contextual bool) bool {
	file := ast.GetSourceFileOfNode(target)
	root := target
	declaration := tsx.Parent(sharedmisc.OutermostExpression(source))
	if ast.GetSourceFileOfNode(source) == file && ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) {
		root = declaration.Name()
	}
	usage := listUse{root: root, contextual: contextual}
	positions := listMutationPositions.InChecker(typeChecker, func() map[listUse]listWrites { return make(map[listUse]listWrites) })
	if positions[usage] == nil {
		positions[usage] = collectListWrites(root, typeChecker, contextual)
	}
	for owner := nearestFunction(target); ; owner = nearestFunction(owner) {
		if first, known := positions[usage][owner]; known && first < target.Pos() {
			return true
		}
		if owner == nil {
			return false
		}
	}
}

func collectListWrites(root *ast.Node, typeChecker *checker.Checker, contextual bool) listWrites {
	// A const alias shares the array. Keep the first write so a later mutation
	// does not invalidate an earlier map, even when the same list is reused.
	file := ast.GetSourceFileOfNode(root)
	// Each invocation of the declaring function gets its own list. Stop
	// following callers there so writes cannot carry across invocations.
	writes := listWrites{nearestFunction(root): file.AsNode().End()}
	bindings := []*ast.Node{root}
	seen := jskit.NewSet(root)
	for i := 0; i < len(bindings); i++ {
		for _, reference := range coresyntaxast.ReferencesOf(bindings[i], file.AsNode(), typeChecker) {
			receiver := sharedmisc.OutermostExpression(reference)
			parent := tsx.Parent(receiver)
			if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == receiver &&
				ast.IsIdentifier(parent.Name()) && coresyntaxast.IsConstDeclaration(parent) && !seen.Has(parent.Name()) {
				seen.Add(parent.Name())
				bindings = append(bindings, parent.Name())
				continue
			}
			if !mutatesList(receiver) {
				continue
			}
			writes.record(reference, typeChecker)
			// Untyped component props are evidence only for contextual React suggestions.
			if !contextual {
				continue
			}
			if callback := collections.UntypedIterationCallback(reference, typeChecker); callback != nil {
				writes.record(tsx.Parent(sharedmisc.OutermostExpression(callback)), typeChecker)
			}
		}
	}
	return writes
}

func mutatesList(receiver *ast.Node) bool {
	access := tsx.Parent(receiver)
	if !collections.IsAccessExpression(access) || tsx.Unreparse(access.Expression()) != receiver {
		return false
	}
	member := sharedmisc.OutermostExpression(access)
	parent := tsx.Parent(member)
	if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == member {
		if method, known := coresyntaxast.StaticMemberName(access); known && listMutators.Has(method) {
			return true
		}
	}
	if ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == member {
		operator := parent.AsBinaryExpression().OperatorToken.Kind
		if operator >= ast.KindFirstAssignment && operator <= ast.KindLastAssignment {
			return true
		}
	}
	return false
}

func listSource(receiver *ast.Node, typeChecker *checker.Checker, contextual bool) *ast.Node {
	target := skipOuterExpressions(receiver)
	if ast.IsIdentifier(target) {
		source := perfanalysis.InitializerOf(target, typeChecker)
		if source != nil && ast.IsArrayLiteralExpression(source) && listChangedBeforeUse(target, source, typeChecker, contextual) {
			return nil
		}
		return source
	}
	return target
}

// A spread of runtime rows can insert or remove items even inside a literal.
func isStaticList(receiver *ast.Node, typeChecker *checker.Checker, contextual bool) bool {
	list := listSource(receiver, typeChecker, contextual)
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return false
	}
	for _, item := range list.Elements() {
		if !ast.IsSpreadElement(item) {
			continue
		}
		source := listSource(item.Expression(), typeChecker, contextual)
		if source == nil || !ast.IsArrayLiteralExpression(source) || slices.ContainsFunc(source.Elements(), ast.IsSpreadElement) {
			return false
		}
	}
	return true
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

func indexKeyAttribute(element, indexParameter *ast.Node, typeChecker *checker.Checker) *ast.Node {
	for _, attribute := range jsxAttributesOf(element) {
		if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != "key" {
			continue
		}
		value := attribute.Initializer()
		var expression *ast.Node
		if value != nil && ast.IsJsxExpression(value) && value.Expression() != nil {
			expression = skipOuterExpressions(value.Expression())
		}
		if expression != nil && isIndexDerived(expression, indexParameter, typeChecker) {
			return attribute
		}
	}
	return nil
}

// `i`, a template literal like row-${i}, `'row-' + i`, `String(i)` or `i.toString()`: a key that changes with the position alone.
func isIndexDerived(expression, indexParameter *ast.Node, typeChecker *checker.Checker) bool {
	target := skipOuterExpressions(expression)
	if ast.IsIdentifier(target) {
		return collections.SameBinding(target, indexParameter, typeChecker)
	}
	if ast.IsTemplateExpression(target) {
		for _, span := range target.AsTemplateExpression().TemplateSpans.Nodes {
			if !isIndexDerived(span.Expression(), indexParameter, typeChecker) {
				return false
			}
		}
		return true
	}
	if ast.IsBinaryExpression(target) {
		operation := target.AsBinaryExpression()
		adds := operation.OperatorToken.Kind == ast.KindPlusToken
		if !adds && operation.OperatorToken.Kind != ast.KindMinusToken {
			return false
		}
		left, right := skipOuterExpressions(operation.Left), skipOuterExpressions(operation.Right)
		if ast.IsNumericLiteral(left) || adds && ast.IsStringLiteralLike(left) {
			return isIndexDerived(right, indexParameter, typeChecker)
		}
		return (ast.IsNumericLiteral(right) || adds && ast.IsStringLiteralLike(right)) &&
			isIndexDerived(left, indexParameter, typeChecker)
	}
	if !ast.IsCallExpression(target) {
		return false
	}
	callee := skipOuterExpressions(target.Expression())
	arguments := tsx.Arguments(target)
	if coresyntaxast.IsUnshadowedGlobal(callee, "String", typeChecker) && len(arguments) == 1 {
		return isIndexDerived(arguments[0], indexParameter, typeChecker)
	}
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "toString" &&
		len(arguments) == 0 &&
		isIndexDerived(callee.Expression(), indexParameter, typeChecker)
}

// Visit the item a map callback actually returns, including conditional items.
// JSX inside the returned item or a nested callback belongs to a different list.
func visitListItem(expression *ast.Node, visit func(*ast.Node)) {
	item := skipOuterExpressions(expression)
	if ast.IsConditionalExpression(item) {
		choice := item.AsConditionalExpression()
		visitListItem(choice.WhenTrue, visit)
		visitListItem(choice.WhenFalse, visit)
		return
	}
	if ast.IsBinaryExpression(item) {
		operation := item.AsBinaryExpression()
		switch operation.OperatorToken.Kind {
		case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
			visitListItem(operation.Left, visit)
			visitListItem(operation.Right, visit)
		case ast.KindAmpersandAmpersandToken, ast.KindCommaToken:
			visitListItem(operation.Right, visit)
		}
		return
	}
	visit(item)
}

func checkListKeys(call *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(call.Expression())
	if name, _ := coresyntaxast.StaticMemberName(callee); name != "map" {
		return
	}
	callback := mapCallback(call)
	if callback == nil {
		return
	}
	parameters := tsx.Parameters(callback)
	var indexParameter *ast.Node
	if len(parameters) >= 2 && parameters[1].Name() != nil && ast.IsIdentifier(parameters[1].Name()) {
		indexParameter = parameters[1].Name()
	}
	var attributes, vueCalls []*ast.Node
	hasReturnedCall := false
	collect := func(item *ast.Node) {
		if ast.IsCallExpression(item) {
			// Ordinary map projections need no receiver type or mutation analysis.
			hasReturnedCall = true
			if collections.IsVueImport(item.Expression(), context.Checker, "h") {
				vueCalls = append(vueCalls, item)
			}
		} else if indexParameter != nil {
			if attribute := indexKeyAttribute(item, indexParameter, context.Checker); attribute != nil {
				attributes = append(attributes, attribute)
			}
		}
	}
	for _, item := range frontendlifecycle.ReturnedExpressions(callback) {
		visitListItem(item, collect)
	}
	if len(attributes) == 0 && len(vueCalls) == 0 {
		return
	}
	if !collections.IsArrayValue(callee.Expression(), context.Checker) || isStaticList(callee.Expression(), context.Checker, !hasReturnedCall) {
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
	checkVueListKeys(vueCalls, context)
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

// Only a proven later value displaces an explicit prop. A spread can itself
// supply the fresh reference, in which case the finding belongs on that value.
func effectiveInlineProp(attribute *ast.Node, later []*ast.Node, context *rule.Context) *ast.Node {
	name := context.NodeText(attribute.Name())
	for _, next := range slices.Backward(later) {
		if ast.IsJsxAttribute(next) {
			if context.NodeText(next.Name()) == name {
				return nil
			}
			continue
		}
		if !ast.IsJsxSpreadAttribute(next) {
			continue
		}
		object := skipOuterExpressions(next.Expression())
		if !ast.IsObjectLiteralExpression(object) {
			continue
		}
		options := coresyntaxast.EffectivePropertyOptions{Checker: context.Checker, GuardSpreadGetters: true}
		property, unknown := coresyntaxast.EffectiveProperty(object, name, &options, 0)
		if !unknown && property != nil {
			return property
		}
	}
	return attribute
}

func checkInlineObjectProps(element *ast.Node, context *rule.Context) {
	tagName := element.TagName()
	if !ast.IsIdentifier(tagName) {
		return
	}
	name := tagName.Text()
	if len(name) == 0 || name[0] >= 'a' && name[0] <= 'z' {
		return
	}
	// JSX outside any function, such as a module-scope element, is created once, not on every render.
	owner := tsx.FindAncestor(element, ast.IsFunctionLike)
	if owner == nil || !isMemoComponent(tagName, context.Checker) || frontendfrontend.ConstantMemoCallback(owner, context.Checker) {
		return
	}
	attributes := element.Attributes().Properties()
	for index, attribute := range attributes {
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
		active := effectiveInlineProp(attribute, attributes[index+1:], context)
		if active != attribute {
			if active == nil || !ast.IsPropertyAssignment(active) {
				continue
			}
			literal = inlineLiteralKind(skipOuterExpressions(active.Initializer()))
			if literal == nil {
				continue
			}
		}
		context.Report(
			active,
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

func changeDetectionProperty(metadata *ast.Node, typeChecker *checker.Checker) (*ast.Node, bool) {
	options := coresyntaxast.EffectivePropertyOptions{
		Checker: typeChecker,
		ResolveSpread: func(value *ast.Node) *ast.Node {
			if ast.IsIdentifier(value) {
				return perfanalysis.InitializerOf(value, typeChecker)
			}
			return nil
		},
	}
	return coresyntaxast.EffectiveProperty(metadata, "changeDetection", &options, 0)
}

// Unknown metadata prevents inserting OnPush, but it does not establish that
// the component already sets a strategy. Keep the contextual advisory then.
func setsChangeDetection(metadata *ast.Node, typeChecker *checker.Checker) bool {
	strategy, unknown := changeDetectionProperty(metadata, typeChecker)
	if !unknown {
		return strategy != nil
	}
	// A later spread can obscure the value of an explicit property.
	return slices.ContainsFunc(metadata.Properties(), func(property *ast.Node) bool {
		name, _ := coresyntaxast.StaticPropertyName(property.Name(), typeChecker)
		return name == "changeDetection"
	})
}

func checkAngularChangeDetection(classNode *ast.Node, component *angularComponent, context *rule.Context) {
	if setsChangeDetection(component.metadata, context.Checker) {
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
	component := componentMetadata(classNode, context.Checker)
	if component != nil {
		checkAngularChangeDetection(classNode, component, context)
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

// A props argument that is a variable could hold a key, so only a missing or literal props object
// counts.
func lacksKnownKey(hCall *ast.Node, typeChecker *checker.Checker) bool {
	props := skipOuterExpressions(astkit.RawArgument(hCall, 1))
	if frontendlifecycle.OptionAbsent(props, typeChecker) {
		return true
	}
	if ast.IsObjectLiteralExpression(props) {
		key, known := frontendlifecycle.ObjectOption(props, "key", typeChecker)
		return known && frontendlifecycle.OptionAbsent(key, typeChecker)
	}
	return ast.IsArrayLiteralExpression(props) || ast.IsStringLiteralLike(props) || ast.IsNumericLiteral(props) ||
		isChildrenArgument(props, typeChecker)
}

// `h('li', row)` passes text or an array as the second argument, which Vue reads as children rather
// than props.
func isChildrenArgument(expression *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(expression))
	return typ.Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) != 0 || typeChecker.IsArrayType(typ)
}

func checkVueListKeys(calls []*ast.Node, context *rule.Context) {
	for _, item := range calls {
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
	checkListKeys(call, context)
	frontendjsx.CheckVueMounted(call, context)
	frontendjsx.CheckVueOptionsMounted(call, context)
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
