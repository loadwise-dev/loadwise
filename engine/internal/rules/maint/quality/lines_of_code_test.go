package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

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
