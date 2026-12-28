package rule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestNodeDispatchKeepsGuardOrderAndFileScope(t *testing.T) {
	const hook Hook = "test.nodes"
	previous := ordered
	t.Cleanup(func() { ordered = previous })
	var events []string
	record := func(name string) func(*Context, *ast.Node) {
		return func(*Context, *ast.Node) { events = append(events, name) }
	}
	skipped := &Entry{Unit: "active", Standalone: true, Node: record("skipped")}
	ordered = map[Hook][]*Entry{hook: {
		{Unit: "active", Standalone: true, Node: record("before")},
		{
			Unit: "active", Standalone: true,
			Guard: func(context *Context) bool {
				events = append(events, "guard")
				return context.Text != "excluded"
			},
			Node: record("after"),
		},
		skipped,
		{Unit: "other", Standalone: true, Node: record("other")},
		{Unit: "active", Node: record("needs program")},
	}}
	scan := &Scan{OnlyUnits: map[string]bool{"active": true}, SkippedEntries: map[*Entry]bool{skipped: true}}
	for _, text := range []string{"included", "excluded"} {
		context := &Context{Text: text, Scan: scan}
		context.RunNode(hook, nil)
		context.RunNode(hook, nil)
	}
	want := []string{"before", "guard", "after", "before", "after", "before", "guard", "before"}
	if !slices.Equal(events, want) {
		t.Fatalf("called %v, want %v", events, want)
	}
}

func BenchmarkNodeDispatch(b *testing.B) {
	const hook Hook = "test.nodes"
	previous := ordered
	b.Cleanup(func() { ordered = previous })
	ordered = map[Hook][]*Entry{}
	for index := range 64 {
		ordered[hook] = append(ordered[hook], &Entry{Standalone: true, Guard: func(*Context) bool { return index%2 == 0 }, Node: func(*Context, *ast.Node) {}})
	}
	context := &Context{Scan: &Scan{}}
	for b.Loop() {
		context.RunNode(hook, nil)
	}
}

func BenchmarkAnalyzerLookup(b *testing.B) {
	previous := analyzers
	b.Cleanup(func() { analyzers = previous })
	analyzers = map[string]*Analyzer{"performance": {Pillar: "performance"}}
	b.RunParallel(func(worker *testing.PB) {
		for worker.Next() {
			if AnalyzerFor("performance") == nil {
				b.Error("missing analyzer")
			}
		}
	})
}
