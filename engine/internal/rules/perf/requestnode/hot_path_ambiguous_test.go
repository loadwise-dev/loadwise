package requestnode

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestCallerCompletenessForIndirectMembers(t *testing.T) {
	for _, sample := range []struct {
		name, binding string
		complete      bool
	}{
		{"getter", "const api = { get loadRows() { return loadRows; } };", false},
		{"shorthand", "const api = { loadRows };", false},
		{"forwarded", "const api = { loadRows: (loadRows!) };", false},
		{"other callback", "const api = { loadRows: (ids: number[]) => ids.length };", true},
		{"method signature", "interface Api { loadRows(ids: number[]): number } const api: Api = { loadRows };", false},
		{"property signature", "const api: { loadRows: typeof loadRows } = { loadRows };", false},
		{"other method", "const api = { loadRows(ids: number[]) { return ids.length; } };", true},
		{"other overload", `class Other {
			loadRows(ids: number[]): number;
			loadRows(ids: string[]): number;
			loadRows(ids: unknown[]) { return ids.length; }
		} const api = new Other();`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"service.ts": "export function loadRows(ids: number[]) { return ids.length; }",
				"boot.ts":    "import { loadRows } from './service'; loadRows([1]);",
				"route.ts": "import { loadRows } from './service'; " + sample.binding +
					" export function handle(req: { ids: number[] }, res: unknown) { return api.loadRows(req.ids); }",
			})
			source := project.File(t, "service.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, source, "performance")
			target := source.Statements.Nodes[0]
			direct := CallersOf(context, target)
			if len(direct) != 1 || ast.GetSourceFileOfNode(direct[0]) != project.File(t, "boot.ts") {
				t.Fatal("expected only the direct startup call")
			}
			calls, complete := AllProjectCallers(context, target)
			if complete != sample.complete || complete && len(calls) != 1 || !complete && calls != nil {
				t.Errorf("got %d callers, complete=%t, want complete=%t", len(calls), complete, sample.complete)
			}
		})
	}
}
