package queryloopsrequest

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Use the same file with either implementation. Each iteration processes
// all call sites with a warm checker, without parsing or building a program.
func BenchmarkTimeoutMethodLookup(b *testing.B) {
	const imports = "import got from 'got'; const client = got; declare const rows: any;\n"
	const unrelated = "rows.map(fn); rows['filter'](fn); rows.then(fn); rows.push(item);\n"
	const eligible = "client.get(url); client['post'](url); rows.get(key); client(url);\n"
	const batches = 40
	for _, sample := range []struct {
		name, body string
		matches    int
	}{
		{"unrelated", unrelated, 0},
		{"mixed", unrelated + eligible, 3},
		{"eligible", eligible, 3},
	} {
		b.Run(sample.name, func(b *testing.B) {
			source := imports + strings.Repeat(sample.body, batches)
			project := testprogram.New(b, map[string]string{"client.ts": source})
			var calls []*ast.Node
			for _, node := range tsx.Preorder(project.File(b, "client.ts")) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			resolve := func(identifier *ast.Node) *model.ModuleBinding {
				return coresyntaxast.ResolveImportedBinding(identifier, project.Checker, nil)
			}
			b.ReportAllocs()
			for b.Loop() {
				matches := 0
				for _, call := range calls {
					if DescribeTimeoutCall(call, resolve) != nil {
						matches++
					}
				}
				if matches != sample.matches*batches {
					b.Fatalf("matched %d calls, want %d", matches, sample.matches*batches)
				}
			}
		})
	}
}
