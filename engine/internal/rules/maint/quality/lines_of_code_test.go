package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLinesOfCodeExcludesStandaloneJSXComments(t *testing.T) {
	for _, sample := range []struct {
		children string
		want     int
	}{
		{"  {/* section */}", 2},
		{"  {/* first\n      second */}\n  {/* third */}", 2},
		{"  <span /> {/* beside an element */}", 3},
		{"  {/* sales */ total}", 3},
		{"  {/* heading */}\n  Read this\n  {/* footer */}", 3},
		{"  Use /* here */ as text", 3},
		{"  first\n\n  second", 4},
		{"  first\r\n  \r\n  second", 4},
		{"  first\u2028\u2029  second", 4},
		{"  {/* heading */}\n  <p>value</p>\n  {count}", 4},
	} {
		source := "const content = <>\n" + sample.children + "\n</>;"
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/page.tsx", Path: "/page.tsx"}, source, core.ScriptKindTSX)
		if got := linesOfCode(file, file.AsNode()); got != sample.want {
			t.Errorf("children %q: got %d lines, want %d", sample.children, got, sample.want)
		}
	}
}

func TestCodeLinesMarkTheLinesOfEcmaScriptPositions(t *testing.T) {
	sources := []string{
		"const a = '😀😀';\r\nconst b = 2;\r\n\r\n// done\r\n",
		"const a = 1;\u2028const b = 2;\u2029\u2029const c = 3;\rconst d = 4;\n",
		"const text = `😀\n\n😀`;\nfunction f(x: number) {\n  return x;\n}",
	}
	for _, source := range sources {
		file := parseTypeScript(source, "lines.ts")
		for start := 0; start <= len(source); start++ {
			for end := start; end <= len(source); end++ {
				lines := &codeLines{lineStarts: file.ECMALineMap(), marked: make([]bool, len(file.ECMALineMap()))}
				lines.add(start, end)
				first, _ := tsx.ECMALineAndCharacter(file, start)
				last, _ := tsx.ECMALineAndCharacter(file, end)
				if lines.count != last-first+1 || !lines.marked[first] || !lines.marked[last] {
					t.Fatalf("%q from %d to %d marks %v, want lines %d to %d", source, start, end, lines.marked, first, last)
				}
			}
		}
	}
}
