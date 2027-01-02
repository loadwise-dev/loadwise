package perf

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPerformanceHookOrderOnFreshTrees(t *testing.T) {
	type site struct {
		kind       ast.Kind
		start, end int
	}
	for name, source := range map[string]string{
		"/project/cast.js":     "register(/** @satisfies {Function} */ (() => { return nested() })); after();",
		"/project/recovery.ts": "register(() => { return nested() }); const broken = ; after();",
	} {
		t.Run(name, func(t *testing.T) {
			parse := func() *ast.SourceFile {
				options := ast.SourceFileParseOptions{FileName: name, Path: tspath.ToPath(name, "/", false)}
				return parser.ParseSourceFile(options, source, core.GetScriptKindFromFileName(name))
			}
			collect := func(file *ast.SourceFile, candidate bool) []site {
				var sites []site
				var calls []string
				visit := func(node *ast.Node) {
					if isBlockHookNode(node) || nodeHook(node) != "" || accepts(HookNode, node) {
						sites = append(sites, site{node.Kind, node.Pos(), node.End()})
					}
					if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) {
						calls = append(calls, node.Expression().Text())
					}
				}
				if candidate {
					walkForHooks(file, visit)
				} else {
					tsx.ForEachDescendant(file.AsNode(), visit)
				}
				if !slices.Equal(calls, []string{"register", "nested", "after"}) {
					t.Fatalf("candidate=%t visited calls %v", candidate, calls)
				}
				return sites
			}
			// Neither walk should depend on the other materializing lazy children.
			first, second := parse(), parse()
			got, want := collect(first, true), collect(second, false)
			if !slices.Equal(got, want) || !slices.Equal(collect(first, false), want) || !slices.Equal(collect(second, true), want) {
				t.Fatalf("hook order changed across walks: candidate %v, reference %v", got, want)
			}
		})
	}
}
