package analysismodule

import (
	"reflect"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestSharedDeclarationsMatchIndependentWalks(test *testing.T) {
	const filename = "/src/example.ts"
	const text = `
		declare function parse(input: string): string
		function run(read = () => 42) {
			if (read()) {
				class Local { method(first, second, third, fourth, fifth, sixth, seventh, eighth) {} }
			} else if (read() === 3) {
				const derive = (value) => {
					const size = value.length
					if (size < 2) return value
					const result = value.slice(1)
					return result.map(item => item + size)
				}
			} else {
				return class { get value() { return read() } }
			}
		}`
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, text, core.ScriptKindTS)
	expected := []*ast.Node{}
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsClassLike(node) || ast.IsFunctionLike(node) && node.Body() != nil {
			expected = append(expected, node)
		}
	})
	for _, file := range []string{"src/example.ts", "src/example.test.ts"} {
		declarations := []*ast.Node{}
		architecturequalitydata.AnalyzeFunctionsWithDeclarations(source, file, nil, &declarations)
		if !slices.Equal(declarations, expected) {
			test.Fatalf("%s: declaration order or coverage changed", file)
		}
		files := vfstest.FromMap(map[string]string{}, true)
		probe := analysis.TestProbe{FileSystem: files}
		minimum := 1
		facts := analysis.DeclarationFacts{Declarations: declarations}
		duplicates := analysis.ExtractImplementationsIn(probe, source, file, &minimum, facts)
		if !reflect.DeepEqual(duplicates, analysis.ExtractImplementations(files, source, file, nil, &minimum)) {
			test.Errorf("%s: duplicate extraction differs", file)
		}
		sizes := quality.CheckSizeLimitsIn(probe, source, file, nil, facts)
		if !reflect.DeepEqual(sizes, quality.CheckSizeLimits(files, source, file, nil, nil)) {
			test.Errorf("%s: size findings differ", file)
		}
	}
}
