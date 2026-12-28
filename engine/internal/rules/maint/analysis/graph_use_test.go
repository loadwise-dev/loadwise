package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestCyclesWithTypeImports(t *testing.T) {
	const fromB = "`b` uses no value from `a`, but `verbatimModuleSyntax` keeps the import in the output. Use only `import type` or `export type` for that file"
	value := func(from, to string) model.ModuleEdge {
		return model.ModuleEdge{From: from, To: to, Line: 1, Column: 1}
	}
	types := func(from, to string) model.ModuleEdge {
		return model.ModuleEdge{From: from, To: to, Line: 2, Column: 1, TypesOnly: true}
	}
	nest := func(from, to string) model.ModuleEdge {
		return model.ModuleEdge{From: from, To: to, Line: 3, Column: 1, NestForwardRef: true}
	}
	cases := map[string]struct {
		edges []model.ModuleEdge
		// want are the starts of the messages after "Dependency cycle: "; an advice about types is written after " | ".
		want []string
	}{
		"values":                         {[]model.ModuleEdge{value("a", "b"), value("b", "a")}, []string{"a → b → a"}},
		"types close the cycle":          {[]model.ModuleEdge{value("a", "b"), types("b", "a")}, []string{"a → b → a | " + fromB}},
		"types imported and exported":    {[]model.ModuleEdge{value("a", "b"), types("b", "a"), types("b", "a")}, []string{"a → b → a | " + fromB}},
		"types beside a value":           {[]model.ModuleEdge{types("a", "b"), value("a", "b"), types("b", "a")}, []string{"a → b → a | " + fromB}},
		"a value beside types":           {[]model.ModuleEdge{value("a", "b"), value("b", "a"), types("b", "a")}, []string{"a → b → a"}},
		"value cycle in the same files":  {[]model.ModuleEdge{types("a", "b"), value("b", "a"), value("a", "c"), value("c", "b")}, []string{"a → c → b → a"}},
		"types link two value cycles":    {[]model.ModuleEdge{value("a", "b"), value("b", "a"), types("b", "c"), value("c", "d"), value("d", "c"), types("d", "a")}, []string{"a → b → a", "c → d → c"}},
		"type cycle beside a value one":  {[]model.ModuleEdge{value("a", "b"), types("b", "a"), value("c", "d"), value("d", "c")}, []string{"a → b → a | " + fromB, "c → d → c"}},
		"a file that takes its own type": {[]model.ModuleEdge{types("a", "a")}, []string{"a → a | `a` uses no value from `a`"}},
		"forward references with a type": {[]model.ModuleEdge{nest("a", "b"), nest("b", "a"), types("b", "a")}, []string{"a → b → a"}},
	}
	for name, test := range cases {
		found := CheckGraph(GraphInput{Files: []string{"a", "b", "c", "d"}, Edges: test.edges})
		if len(found) != len(test.want) {
			t.Errorf("%s: %d findings, want %d", name, len(found), len(test.want))
			continue
		}
		for index, want := range test.want {
			message := found[index].String("message")
			path, advice, aboutTypes := strings.Cut(want, " | ")
			if !strings.HasPrefix(message, "Dependency cycle: "+path+". Modules in a cycle") || !strings.Contains(message, advice) ||
				strings.Contains(message, "import type") != aboutTypes || found[index].String("contextualReason") != "" {
				t.Errorf("%s: %s (%s)", name, message, found[index].String("contextualReason"))
			}
		}
	}
}
