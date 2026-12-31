package queryloopstransaction

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestAwaitedLocalsByScope(t *testing.T) {
	for _, testCase := range []struct {
		body    string
		awaited bool
	}{
		{"const pending = write(); await pending;", true},
		{"if (ready) { const pending = write(); await pending; }", true},
		{"if (ready) { const pending = write(); { { await pending; } } }", true},
		{"if (ready) { const pending = write(); later(async () => { await pending; }); }", false},
		{"if (ready) { const pending = write(); } { const pending = other(); await pending; }", false},
		{"for (const pending = write(); ready;) { await pending; }", true},
		{"switch (1) { case 1: const pending = write(); break; default: await pending; }", true},
		{"try { const pending = write(); await pending; } catch { }", true},
		{"while (ready) { if (retried) await pending; const pending = write(); }", true},
		// Only a constant is followed: a `var` or `let` can hold another promise by the time it is awaited.
		{"var pending = write(); await pending;", false},
		{"if (ready) { var pending = write(); } await pending;", false},
		{"for (var pending = write(); ready;) { } await pending;", false},
		{"try { throw 1; } catch { var pending = write(); } await pending;", false},
		{"await pending; var pending = write();", false},
		{"let pending = write(); await pending;", false},
	} {
		project := testprogram.New(t, map[string]string{"main.ts": `declare function write(): Promise<void>;
declare function other(): Promise<void>;
declare function later(callback: () => unknown): void;
export async function run(ready: boolean, retried: boolean) { ` + testCase.body + " }\n"})
		write := testprogram.Find(project.File(t, "main.ts"), func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && node.Expression().Text() == "write"
		})
		consumer := AwaitedWorkConsumer(write, project.Checker, func(*ast.Node) bool { return false }, nil)
		if awaited := consumer != nil && ast.IsAwaitExpression(consumer); awaited != testCase.awaited {
			t.Errorf("%s: awaited = %v, want %v", testCase.body, awaited, testCase.awaited)
		}
	}
}
