package jsre

import (
	"strings"
	"sync"
	"testing"
)

func TestConcurrentBooleanMatches(test *testing.T) {
	pattern := MustCompile(`(?:^|\s)(['"])(?:😀|α|�)\1$`, "")
	inputs := []string{
		"", `"😀"`, "'α'", " '\xff'", `"😀'`, "no match",
		strings.Repeat(" ", maxPooledTextBytes-len("'α'")) + "'α'",
		strings.Repeat(" ", maxPooledTextBytes) + "'α'",
	}
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for _, text := range inputs {
				expected, err := pattern.mustCompiled(false).regex.MatchString(text)
				if err != nil {
					test.Error(err)
					return
				}
				if got := pattern.Test(text); got != expected {
					test.Errorf("Test on %d bytes returned %v, want %v", len(text), got, expected)
				}
			}
		})
	}
	workers.Wait()
}

func BenchmarkBooleanMatch(benchmark *testing.B) {
	pattern := MustCompile(`(^|[^\w])export\s+default\s+\w+`, "")
	for _, source := range []struct{ name, text string }{
		{"path", "src/helpers/no-match.ts"},
		{"line", strings.Repeat("let component = value; ", 8)},
		{"file", strings.Repeat("const component = value;\n", 256)},
		{"unicode", strings.Repeat("const اسم = '😀';\n", 160) + "export default component;"},
	} {
		benchmark.Run(source.name, func(benchmark *testing.B) {
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				pattern.Test(source.text)
			}
		})
	}
}
