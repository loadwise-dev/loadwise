package asyncasync

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestHarmlessRejectionVisits(t *testing.T) {
	const source = `
		async function quiet() {}
		async function failing() { await Promise.reject(new Error()) }
		let replaced = async () => { await Promise.reject(new Error()) };
		replaced = async () => {};
		async function shared() { await quiet() }
		async function batch() { await shared(); await shared() }
		const callback = async () => { await quiet(); await replaced(); await failing() };
		quiet();
		batch();
		callback();
	`
	project := testprogram.New(t, map[string]string{"visits.ts": source})
	file := project.File(t, "visits.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	calls := make(map[string]*ast.Node)
	for _, statement := range tsx.Statements(file.AsNode()) {
		if ast.IsExpressionStatement(statement) && ast.IsCallExpression(statement.Expression()) {
			call := statement.Expression()
			calls[call.Expression().Text()] = call
		}
	}
	for _, name := range []string{"quiet", "batch", "callback"} {
		call := calls[name]
		if call == nil {
			t.Fatalf("missing call to %s", name)
		}
		helper := calleeImplementation(call, context)
		if helper == nil {
			t.Fatalf("missing implementation for %s", name)
		}
		search := newRejectionSearch()
		if name == "callback" {
			// A callback starts with a root but no active helper. The mutable
			// binding cannot be reused and must not mask the later failure.
			if !uncaughtRejection(nil, helper, context, search) {
				t.Fatal("missed a rejection after a harmless callback sibling")
			}
		} else if implementationMayReject(call, helper, context, search) {
			t.Fatalf("expected a harmless call to %s", name)
		}
		if search.root != helper || len(search.active) != 0 {
			t.Fatal("root or active path changed after the search")
		}
		switch name {
		case "quiet":
			if search.harmless != nil {
				t.Error("a leaf root allocated a memo without a downstream reader")
			}
		case "batch":
			// Two shared() sites visit the same quiet() call at the same depth.
			if len(search.harmless) != 3 {
				t.Errorf("got %d memoized calls, want three nested sites", len(search.harmless))
			}
			for visit, paths := range search.harmless {
				if visit.depth == 0 || len(paths) != 1 {
					t.Errorf("unexpected depth %d or path count %d", visit.depth, len(paths))
				}
			}
		case "callback":
			if len(search.harmless) != 1 {
				t.Fatalf("got %d memoized callback calls, want quiet() only", len(search.harmless))
			}
			for visit := range search.harmless {
				if visit.depth != 0 || visit.invocation.Expression().Text() != "quiet" {
					t.Fatal("expected only the depth-zero quiet() visit")
				}
			}
		}
	}
}
