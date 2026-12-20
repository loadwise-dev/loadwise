// Port of lib/performance/frontend/lifecycle-leaks.ts.
package frontendlifecycle

// The resources a component lifecycle hook can start and must release: timers, global listeners,
// sockets, observers and endless subscriptions. Shared by the React, Vue, Angular, Svelte, Solid and
// Lit cleanup rules.

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

var definiteLeakConstructors = jskit.NewSet("WebSocket", "EventSource")
var observerConstructors = jskit.NewSet("ResizeObserver", "IntersectionObserver", "MutationObserver")

const SUBSCRIBE_MAY_COMPLETE_REASON = "The source may complete on its own (route params, single-emission or finite observables); dismiss if it does."
const observerReason = "An observer attached to an element the component owns is collected with that element; it leaks when attached to document-level targets."

// Leak is the TS interface Leak; an empty Reason is the TS undefined.
type Leak struct {
	Label   string
	Release string
	Reason  string
}

func leakOfConstructor(node *ast.Node, checkerAdapter *checker.Checker) *Leak {
	if !ast.IsIdentifier(node.Expression()) || !collections.IsBrowserGlobal(node.Expression(), checkerAdapter) {
		return nil
	}
	name := node.Expression().Text()
	if definiteLeakConstructors.Has(name) {
		return &Leak{Label: "new " + name + "()", Release: "close"}
	}
	if observerConstructors.Has(name) {
		return &Leak{Label: "new " + name + "()", Release: "disconnect", Reason: observerReason}
	}
	return nil
}

// LeakOfNode returns nil where the TS returns undefined.
func LeakOfNode(node *ast.Node, checkerAdapter *checker.Checker) *Leak {
	if ast.IsNewExpression(node) {
		return leakOfConstructor(node, checkerAdapter)
	}
	if !ast.IsCallExpression(node) {
		return nil
	}
	name, _ := collections.CalleeName(node)
	if name == "setInterval" && IsTimerGlobal(node.Expression(), checkerAdapter) {
		return &Leak{Label: "setInterval()", Release: "clearInterval"}
	}
	callee := callsyntax.SkipOuterExpressions(node.Expression())
	if name == "addEventListener" &&
		ast.IsPropertyAccessExpression(callee) &&
		collections.IsGlobalEventTarget(callee.Expression(), checkerAdapter) {
		return &Leak{Label: "addEventListener()", Release: "removeEventListener"}
	}
	if kind, ok := UnmanagedSubscription(node, checkerAdapter, nil); ok {
		leak := &Leak{Label: "subscribe()", Release: "unsubscribe"}
		if kind == SubscriptionKindUnknown {
			leak.Reason = SUBSCRIBE_MAY_COMPLETE_REASON
		}
		return leak
	}
	return nil
}
