package collectionanalysis

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func callerResolver(project *testprogram.Project, file *ast.SourceFile) resolveSymbol {
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	trace := &Trace{Context: &model.PerformanceRuleContext{Context: context}}
	return func(node *ast.Node) *ast.Symbol { return SymbolOf(node, trace) }
}

func TestCollectionCallerIdentifiers(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"api.ts": `
export function readRows(rows: number[]) {}
export class Store { collect(rows: number[]) {} }
export function forward(rows: number[]) {}`,
		"use.ts": `import { read\u0052ows, Store, forward } from "./api";
read\u0052ows([1]);
new Store().coll\u0065ct([2]);
const alias = forward;
alias([3]);`,
		"other.ts":    `const other = { collect() {} }; other.collect();`,
		"api.test.ts": `import { readRows } from "./api"; readRows([]);`,
	})
	file := project.File(t, "api.ts")
	use := project.File(t, "use.ts")
	resolve := callerResolver(project, file)
	for _, name := range []string{"readRows", "collect", "forward"} {
		fn := testprogram.Find(file, func(node *ast.Node) bool {
			return IsFunctionWithBody(node) && node.Name() != nil && node.Name().Text() == name
		})
		if fn == nil {
			t.Fatalf("missing declaration %s", name)
		}
		callers, ok := CallersOf(fn, project.Program, resolve)
		if name == "forward" {
			if ok || len(callers) != 0 {
				t.Error("passing a function as a value must keep its callers unknown")
			}
		} else if !ok || len(callers) != 1 || ast.GetSourceFileOfNode(callers[0]) != use {
			t.Errorf("%s: %d callers, ok=%v, want one escaped invocation", name, len(callers), ok)
		}
	}
}

// Run against both revisions. Bypass CallersOf's result cache, keeping the
// per-file and symbol caches used when another function needs the same files.
func BenchmarkCollectionCallerSearch(b *testing.B) {
	const projectFiles = 160
	const source = "export function fetchRows(rows: number[]) {}"
	for _, sample := range []struct{ name, extra string }{
		{"absent", ""},
		{"substring", "export const fetchRowsCached = true;"},
		{"sharedName", "export const client = { fetchRows() {} }; client.fetchRows();"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			files := map[string]string{
				"api.ts": source,
				"use.ts": `import { fetchRows } from "./api"; fetchRows([1]);`,
			}
			body := strings.Repeat("  rows.push(rows.length);\n", 120)
			for index := range projectFiles {
				files[fmt.Sprintf("module%d.ts", index)] = "export function update(rows: number[]) {\n" + body + "}\n" + sample.extra
			}
			project := testprogram.New(b, files)
			file := project.File(b, "api.ts")
			fn := testprogram.Find(file, ast.IsFunctionDeclaration)
			resolve := callerResolver(project, file)
			if callers, ok := collectCallers(fn, fn.Name(), project.Program, resolve); !ok || len(callers) != 1 {
				b.Fatalf("got %d callers, ok=%v", len(callers), ok)
			}
			b.ReportAllocs()
			for b.Loop() {
				collectCallers(fn, fn.Name(), project.Program, resolve)
			}
		})
	}
}
