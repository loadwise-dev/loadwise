package frontendjsx

// Vue `onMounted` and options-API `mounted` cleanup: reports resources started on mount that no unmount hook releases.

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func enclosingScope(node *ast.Node) *ast.Node {
	current := tsx.Parent(node)
	for current != nil && !ast.IsFunctionLike(current) && !ast.IsSourceFile(current) {
		current = tsx.Parent(current)
	}
	return current
}

var scopeTeardownsKey = rule.NewKey[map[*ast.Node]*frontendlifecycle.Teardowns]("frontendjsx.scope-teardowns")

// scopeTeardowns is read once for all the mount hooks of a setup function.
func scopeTeardowns(scope *ast.Node, typeChecker *checker.Checker) *frontendlifecycle.Teardowns {
	scopes := scopeTeardownsKey.InChecker(typeChecker, func() map[*ast.Node]*frontendlifecycle.Teardowns {
		return map[*ast.Node]*frontendlifecycle.Teardowns{}
	})
	if scopes[scope] == nil {
		scopes[scope] = frontendlifecycle.ReadTeardowns(scopeUnmountBodies(scope, typeChecker), typeChecker)
	}
	return scopes[scope]
}

func scopeUnmountBodies(scope *ast.Node, typeChecker *checker.Checker) []frontendlifecycle.TeardownBody {
	bodies := []frontendlifecycle.TeardownBody{}
	frontendlifecycle.WalkVueExecution(scope, typeChecker, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		name, _ := collections.ImportedName(node.Expression(), typeChecker, collections.VUE_MODULES)
		if name != "onUnmounted" && name != "onBeforeUnmount" && name != "onScopeDispose" {
			return
		}
		arguments := tsx.Arguments(node)
		if len(arguments) == 0 {
			return
		}
		cleanup := callsyntax.SkipOuterExpressions(arguments[0])
		bodies = append(bodies, frontendlifecycle.CleanupBody(cleanup, typeChecker))
	})
	return bodies
}

// Only straight-line assignments prove that a later acquisition overwrites an earlier one. Nil is the TS undefined.
func assignmentBlock(node *ast.Node) *ast.Node {
	owner := tsx.Parent(sharedmisc.OutermostExpression(node))
	if ast.IsVariableDeclaration(owner) &&
		ast.IsVariableDeclarationList(tsx.Parent(owner)) &&
		ast.IsVariableStatement(tsx.Parent(tsx.Parent(owner))) &&
		ast.IsBlock(tsx.Parent(tsx.Parent(tsx.Parent(owner)))) {
		return tsx.Parent(tsx.Parent(tsx.Parent(owner)))
	}
	if ast.IsBinaryExpression(owner) && ast.IsExpressionStatement(tsx.Parent(owner)) && ast.IsBlock(tsx.Parent(tsx.Parent(owner))) {
		return tsx.Parent(tsx.Parent(owner))
	}
	return nil
}

func matchesArraySlot(owner *ast.Node, acquisition *ast.Node, name string) bool {
	index := 0
	dynamic := false
	for _, element := range owner.Elements() {
		if element == acquisition {
			if dynamic {
				// Number(name) is NaN when the name is not numeric, and NaN >= index is false.
				number, ok := jskit.ToNumber(name)
				return ok && number >= float64(index)
			}
			return name == strconv.Itoa(index)
		}
		if ast.IsSpreadElement(element) {
			spread := callsyntax.SkipOuterExpressions(element.Expression())
			// A dynamic spread leaves the slot uncertain. Avoid reporting a possible match.
			if !ast.IsArrayLiteralExpression(spread) || containsSpread(spread.Elements()) {
				dynamic = true
			} else {
				index += len(spread.Elements())
			}
		} else {
			index++
		}
	}
	return false
}

// containsSpread is `elements.some(ts.isSpreadElement)`.
func containsSpread(elements []*ast.Node) bool {
	for _, element := range elements {
		if ast.IsSpreadElement(element) {
			return true
		}
	}
	return false
}

var releasedHandlesKey = rule.NewKey[map[*ast.Node]*ast.Node]("frontendjsx.released-handles")

// releasedHandle is what a call named after the release acts on, or nil. Each call is read once, however many resources
// it is compared with.
func releasedHandle(call *ast.Node, release string, typeChecker *checker.Checker) *ast.Node {
	handles := releasedHandlesKey.InChecker(typeChecker, func() map[*ast.Node]*ast.Node { return map[*ast.Node]*ast.Node{} })
	handle, known := handles[call]
	if !known {
		handle = readReleasedHandle(call, release, typeChecker)
		handles[call] = handle
	}
	return handle
}

func readReleasedHandle(call *ast.Node, release string, typeChecker *checker.Checker) *ast.Node {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if release == "clearInterval" {
		arguments := tsx.Arguments(call)
		if !frontendlifecycle.IsTimerGlobal(callee, typeChecker) || len(arguments) == 0 {
			return nil
		}
		return frontendlifecycle.AliasTarget(arguments[0], typeChecker)
	}
	member, ok := coresyntaxast.MemberAccess(callee)
	if !ok {
		return nil
	}
	return frontendlifecycle.AliasTarget(member.Receiver, typeChecker)
}

func matchingVueRelease(node *ast.Node, release string, call *ast.Node, typeChecker *checker.Checker) bool {
	if release == "removeEventListener" {
		return frontendlifecycle.Releases(node, release, call, typeChecker)
	}
	receiver := releasedHandle(call, release, typeChecker)
	if receiver == nil {
		return false
	}
	acquisition := sharedmisc.OutermostExpression(node)
	owner := tsx.Parent(acquisition)
	if ast.IsArrayLiteralExpression(owner) {
		slot, ok := coresyntaxast.MemberAccess(receiver)
		if !ok || !frontendlifecycle.SameValue(frontendlifecycle.HandleTarget(owner), slot.Receiver, typeChecker) {
			return false
		}
		return matchesArraySlot(owner, acquisition, slot.Name)
	}
	return frontendlifecycle.SameSnapshot(frontendlifecycle.HandleTarget(node), receiver, typeChecker)
}

// acquiredLeak is one entry of the TS `acquired` list.
type acquiredLeak struct {
	node      *ast.Node
	leak      *frontendlifecycle.Leak
	firstCall int
	proof     *rule.Object
}

// The first later acquisition that writes its handle over the earlier one in the same block.
func overwritingLeak(later []*acquiredLeak, earlier *acquiredLeak, typeChecker *checker.Checker) *acquiredLeak {
	if earlier.leak.Release == "removeEventListener" {
		return nil
	}
	block := assignmentBlock(earlier.node)
	if block == nil {
		return nil
	}
	for _, next := range later {
		if next.leak.Release == earlier.leak.Release &&
			assignmentBlock(next.node) == block &&
			frontendlifecycle.SameValue(frontendlifecycle.HandleTarget(earlier.node), frontendlifecycle.HandleTarget(next.node), typeChecker) {
			return next
		}
	}
	return nil
}

// unmatchedVueLeak is the first interval that nothing can clear, else the first without a release, else nil.
func unmatchedVueLeak(callback *ast.Node, context *rule.Context, getTeardowns func() *frontendlifecycle.Teardowns) *acquiredLeak {
	typeChecker := context.Checker
	var firstUnproven *acquiredLeak
	// Invoked helpers can be declared after their call sites, so compare traversal order.
	acquired := []*acquiredLeak{}
	calls := []*ast.Node{}
	frontendlifecycle.WalkVueExecution(callback, typeChecker, func(node *ast.Node) {
		if leak := frontendlifecycle.LeakOfNode(node, typeChecker); leak != nil {
			acquired = append(acquired, &acquiredLeak{node: node, leak: leak, firstCall: len(calls)})
		}
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	if len(acquired) == 0 {
		return nil
	}
	teardowns := getTeardowns()
	releaseNames := make([]string, len(calls))
	for index, call := range calls {
		releaseNames[index], _ = frontendlifecycle.VueReleaseName(call, typeChecker)
	}
	for index, entry := range acquired {
		node, leak, firstCall := entry.node, entry.leak, entry.firstCall
		overwritten := overwritingLeak(acquired[index+1:], entry, typeChecker)
		matches := func(call *ast.Node) bool {
			return matchingVueRelease(node, leak.Release, call, typeChecker)
		}
		target := frontendlifecycle.HandleTarget(node)
		// Distinct writes to a local can still be released through a saved alias.
		canCompareSnapshots := overwritten != nil && overwritten.node != node && target != nil && ast.IsIdentifier(target)
		// A release after the overwrite reaches only the later handle.
		end := len(calls)
		if overwritten != nil && !canCompareSnapshots {
			end = overwritten.firstCall
		}
		released := false
		for callIndex := firstCall; callIndex < end && !released; callIndex++ {
			released = releaseNames[callIndex] == leak.Release && matches(calls[callIndex])
		}
		if released {
			continue
		}
		if overwritten == nil && teardowns.MayRelease(leak.Release, matches) {
			continue
		}
		// A listener is no proof here: page layouts, which live as long as the page, often leave theirs in place.
		if leak.Reason == "" && leak.Release == "clearInterval" {
			entry.proof = LeakProof(node, leak, context)
		}
		if entry.proof != nil {
			return entry
		}
		if firstUnproven == nil {
			firstUnproven = entry
		}
	}
	return firstUnproven
}

func CheckVueMounted(call *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	callback := callsyntax.SkipOuterExpressions(arguments[0])
	if !ast.IsFunctionLike(callback) {
		return
	}
	if !collections.IsVueImport(call.Expression(), context.Checker, "onMounted") {
		return
	}
	unmatched := unmatchedVueLeak(callback, context, func() *frontendlifecycle.Teardowns {
		return scopeTeardowns(enclosingScope(call), context.Checker)
	})
	if unmatched == nil {
		return
	}
	leak := unmatched.leak
	context.Report(
		call,
		"vue-watch-missing-cleanup",
		"`onMounted` registers `"+leak.Label+"` without an apparent unmount cleanup, leaking resources when the Vue component unmounts. Release it with `onUnmounted` or `onScopeDispose`.",
		leak.Reason,
		unmatched.proof,
	)
}

// Options API: `defineComponent({ mounted() { ... } })` with no unmount hook that could release what it started.
func CheckVueOptionsMounted(call *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	options := callsyntax.SkipOuterExpressions(arguments[0])
	if !ast.IsObjectLiteralExpression(options) {
		return
	}
	if !collections.IsVueImport(call.Expression(), context.Checker, "defineComponent") {
		return
	}
	effective := frontendlifecycle.EffectiveOptions(options, context.Checker)
	if effective == nil {
		return
	}
	mounted, ok := effective.Get("mounted")
	if !ok || mounted == nil {
		return
	}
	body := frontendlifecycle.OptionsHookBody(mounted)
	// Only a `mounted` written in this call is reported, never one a spread brings in.
	if body == nil || tsx.Parent(mounted) != options {
		return
	}
	unmatched := unmatchedVueLeak(body, context, func() *frontendlifecycle.Teardowns {
		return frontendlifecycle.ReadTeardowns(frontendlifecycle.TeardownBodies(effective, context.Checker), context.Checker)
	})
	if unmatched == nil {
		return
	}
	leak := unmatched.leak
	context.Report(
		mounted,
		"vue-watch-missing-cleanup",
		"`mounted` registers `"+leak.Label+"` without a `beforeUnmount` or `unmounted` hook that releases it, leaking resources when the Vue component unmounts. Release it in `beforeUnmount`.",
		leak.Reason,
		unmatched.proof,
	)
}
