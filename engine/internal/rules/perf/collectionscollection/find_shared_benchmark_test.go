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

// Unlike BenchmarkFindLookupFacts, every lookup probes the same array and
// property. Recreate the file context so each iteration pays for indexing.
func BenchmarkSharedFindLookupFacts(b *testing.B) {
	for _, count := range []int{1, 4, 16, 128, 512} {
		b.Run(fmt.Sprintf("probes=%d", count), func(b *testing.B) {
			const header = "declare const rows: {id: string}[], keys: string[];\n"
			const lookup = "rows.find(row => row.id === keys[%d]);\n"
			var source strings.Builder
			source.WriteString(header)
			for i := range count {
				fmt.Fprintf(&source, lookup, i)
			}
			const fileName = "shared.ts"
			project := testprogram.New(b, map[string]string{fileName: source.String()})
			file := project.File(b, fileName)
			var calls []*ast.Node
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			if len(calls) != count {
				b.Fatalf("got %d calls, want %d", len(calls), count)
			}
			b.ReportAllocs()
			for b.Loop() {
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
				for _, call := range calls {
					facts := findLookupFacts(call, findKeySides(call), context)
					if facts == nil || !facts.InferKey || facts.KeyType != "string" {
						b.Fatal("missing shared lookup key")
					}
				}
			}
		})
	}
}
