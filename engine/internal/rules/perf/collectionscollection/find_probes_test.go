package collectionscollection

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestFindReturnExpressionDoesNotRepeat(t *testing.T) {
	const source = `
	function check(keys: string[], rows: {id: string}[]) {
		for (const key of keys) if (key) return rows.find(row => row.id === key);
		for (const key of keys) { return rows.findIndex(row => row.id === key); }
		for (const key of keys) { if (rows.find(row => row.id === key)) return key; }
		for (const key of keys) { (() => { return rows.find(row => row.id === key); })(); }
		for (const key of keys) { try { return rows.find(row => row.id === key); } finally { continue; } }
		return keys.map(key => { return rows.find(row => row.id === key); });
	}`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reported []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, tsx.ECMALine(file, report.Node.Pos())+1)
	}
	tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
		if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) {
			CheckFind(call, context)
		}
	})
	if fmt.Sprint(reported) != "[5 6 7 8]" {
		t.Fatalf("expected only repeatable lookups on lines 5–8, got %v", reported)
	}
}

func TestFindControlFlowContext(t *testing.T) {
	const lookup = "keys.filter(key => !rows.find(row => row.id === key))"
	const loop = "for (const key of keys) { if (rows.find(row => row.id === key)) "
	for _, sample := range []struct {
		body       string
		contextual bool
	}{
		{"if (mismatch) { const missing = " + lookup + "; throw new Error(missing.join(',')); }", true},
		{"if (mismatch) { throw new Error(" + lookup + ".join(',')); }", true},
		{"if (mismatch) { const missing = " + lookup + "; return missing; }", false},
		{"if (mismatch) { const missing = " + lookup + "; throw new Error('missing'); }", false},
		{"if (mismatch) { const missing = " + lookup + "; publish(missing); throw new Error(missing); }", false},
		{"const missing = " + lookup + "; if (missing.length) throw new Error(missing);", false},
		{loop + "{ return key; } }", true},
		{loop + "return key; }", true},
		{loop + "consume(key); }", false},
		{loop + "return other; }", false},
		{loop + "{ const key = other; return key; } }", false},
	} {
		source := "function check(keys: string[], rows: {id: string}[], mismatch: boolean) { " + sample.body + " }"
		project := testprogram.New(t, map[string]string{"probe.ts": source})
		file := project.File(t, "probe.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		var reports []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reports = append(reports, report.ContextualReason)
		}
		tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
			if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) && call.Expression().Name().Text() == "find" {
				CheckFind(call, context)
			}
		})
		if len(reports) != 1 || (reports[0] != "") != sample.contextual {
			t.Errorf("%s: got %q, want one finding with contextual=%t", sample.body, reports, sample.contextual)
		}
	}
}

func TestFindProbesShareOnlyAnArrayAndPath(t *testing.T) {
	const source = `
	declare const rows: {id: string, code: number}[];
	declare const probe: string | null;
	declare const other: number;
	rows.find(row => row.id === "a");
	rows.find(item => probe === item.id);
	rows.find(item => item.code === other);
	function lookup(rows: {id: number}[]) {
		return rows.find(row => row.id === other);
	}
	type Tagged = {kind: "row"} | {kind: "header"};
	declare const entries: Tagged[];
	entries.find((entry): boolean => entry.kind === "row");
	entries.find((entry): entry is {kind: "header"} => entry.kind === "header");
	`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var got []string
	tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
		if !ast.IsCallExpression(call) {
			return
		}
		facts := findLookupFacts(call, findKeySides(call), context)
		if facts == nil {
			got = append(got, "narrowed")
			return
		}
		got = append(got, fmt.Sprintf("%s (%t)", facts.KeyType, facts.InferKey))
	})
	const want = "string | null (false), string | null (false), number (true), number (true), narrowed, narrowed"
	if actual := strings.Join(got, ", "); actual != want {
		t.Errorf("got %s, want %s", actual, want)
	}
}

func BenchmarkFindLookupFacts(b *testing.B) {
	for _, count := range []int{1, 16, 128} {
		b.Run(fmt.Sprintf("arrays=%d", count), func(b *testing.B) {
			var source strings.Builder
			for i := range count {
				fmt.Fprintf(&source, "function lookup%d(rows: {id: string}[], ids: string[]) { return ids.map(id => rows.find(row => row.id === id)); }\n", i)
			}
			project := testprogram.New(b, map[string]string{"lookups.ts": source.String()})
			file := project.File(b, "lookups.ts")
			var calls []*ast.Node
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) && findKeySides(node) != nil {
					calls = append(calls, node)
				}
			})
			if len(calls) != count {
				b.Fatalf("got %d calls, want %d", len(calls), count)
			}
			b.ReportAllocs()
			for b.Loop() {
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
				for _, call := range calls {
					facts := findLookupFacts(call, findKeySides(call), context)
					if facts == nil || !facts.InferKey || facts.KeyType != "string" {
						b.Fatal("missing lookup key")
					}
				}
			}
		})
	}
}
