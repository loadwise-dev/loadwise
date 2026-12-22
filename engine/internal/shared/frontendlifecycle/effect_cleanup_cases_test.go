package frontendlifecycle_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// Cases of test/performance/frontend/effect-cleanup.test.ts and effect-cleanup-branch.test.ts.

func noLibraries(options *core.CompilerOptions) { options.NoLib = core.TSTrue }

// releasesOf answers, for each removal statement after the first acquisition statement, whether it releases it.
func releasesOf(t *testing.T, source string) []bool {
	t.Helper()
	project := testprogram.New(t, map[string]string{"effect.ts": source}, noLibraries)
	calls := []*ast.Node{}
	for _, statement := range project.File(t, "effect.ts").Statements.Nodes {
		if ast.IsExpressionStatement(statement) {
			calls = append(calls, statement.Expression())
		}
	}
	released := []bool{}
	for _, removal := range calls[1:] {
		released = append(released, frontendlifecycle.Releases(calls[0], "removeEventListener", removal, project.Checker))
	}
	return released
}

func TestListenerTeardownAcceptsTypeOnlyWrappersButKeepsIdentity(t *testing.T) {
	got := releasesOf(t, `declare const window: EventTarget;
declare const eventName: string;
declare const listener: (event: CustomEvent) => void;
declare const unrelated: EventListener;
const options = { capture: (true as const)! };
window.addEventListener(eventName, listener as EventListener, (options as AddEventListenerOptions));
window.removeEventListener((eventName), (listener as EventListener)!, ({ capture: (true as const) } satisfies EventListenerOptions));
window.removeEventListener(eventName, unrelated as EventListener, true);
window.removeEventListener(eventName, listener as EventListener, false);
window.removeEventListener(eventName, listener.bind(window) as EventListener, true);
`)
	if !slices.Equal(got, []bool{true, false, false, false}) {
		t.Errorf("released %v", got)
	}
}

func TestListenerTeardownMatchesASharedCaptureVariable(t *testing.T) {
	got := releasesOf(t, `declare const window: EventTarget;
declare const listener: EventListener;
declare const capture: boolean;
declare const otherCapture: boolean;
window.addEventListener('click', listener, { once: true, capture });
window.removeEventListener('click', listener, { capture });
window.removeEventListener('click', listener, { once: true, capture: otherCapture });
`)
	if !slices.Equal(got, []bool{true, false}) {
		t.Errorf("released %v", got)
	}
}

func TestEffectCleanupFollowsTheBranchThatRegisteredTheListener(t *testing.T) {
	const generator = "return function* () { window.removeEventListener(eventName, listener, true); };"
	for _, test := range []struct {
		fixture  string
		disposed bool
		async    bool
	}{
		{"if (visible) { acquire; cleanup; }", true, false},
		{"if (visible) { acquire; cleanup; }", false, true},
		{"acquire; cleanup;", false, true},
		{"if (visible) { acquire; " + generator + " }", false, false},
		{"acquire; " + generator, false, false},
		{"if (visible) { acquire; window.addEventListener(eventName, listener); cleanup; }", false, false},
		{"if (visible) { acquire; callUnknownFunction(); cleanup; }", false, false},
		{"if (visible) { acquire; } else { cleanup; }", false, false},
		{"if (visible) { acquire; return unknownCleanup; }", false, false},
		{"if (visible) { acquire; if (abandon) return; cleanup; }", false, false},
		{"if (visible) { acquire; if (abandon) { cleanup; } }", false, false},
		{"if (visible) { acquire; return () => window.removeEventListener(eventName, listener, false); }", false, false},
		{"try { if (visible) { acquire; cleanup; } } finally { return; }", false, false},
	} {
		body := strings.Replace(test.fixture, "acquire;", "window.addEventListener(eventName, listener, { capture: true, passive: true });", 1)
		body = strings.Replace(body, "cleanup;", "return () => window.removeEventListener(eventName, listener, { capture: true });", 1)
		keyword := ""
		if test.async {
			keyword = "async "
		}
		project := testprogram.New(t, map[string]string{"effect.ts": "declare const window: EventTarget, eventName: string, listener: EventListener;\n" +
			"declare const visible: boolean, abandon: boolean;\n" + keyword + "function effect() { " + body + " }"}, noLibraries)
		sourceFile := project.File(t, "effect.ts")
		effect := testprogram.Find(sourceFile, ast.IsFunctionDeclaration).Body()
		listener := testprogram.Find(sourceFile, func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
				node.Expression().Name().Text() == "addEventListener"
		})
		cleanup := frontendlifecycle.EffectCleanupEffectCleanup(effect)
		disposed := frontendlifecycle.EffectDisposes(cleanup, listener, project.Checker, func(release *ast.Node) bool {
			return frontendlifecycle.Releases(listener, "removeEventListener", release, project.Checker)
		})
		if disposed != test.disposed {
			t.Errorf("%s (async %v): disposed %v", test.fixture, test.async, disposed)
		}
	}
}
