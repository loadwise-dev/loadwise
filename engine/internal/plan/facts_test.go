package plan

import (
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

type factReader struct {
	tsconfig.Host
	source string
}

func (reader factReader) ReadFile(file string) (string, bool) {
	switch file {
	case "missing.ts":
		return "", false
	case "bootstrap.ts", "last.ts":
		return "bootstrapApplication(App)", true
	default:
		return reader.source, true
	}
}

func TestFactMatcherAcrossWorkers(t *testing.T) {
	run := sourceRun{host: factReader{source: "export const id = 1"}, components: &sharedmisc.ComponentScripts{}}
	// The final chunk has one file, with a fact that no earlier chunk can supply.
	files := make([]string, 257)
	for index := range files {
		files[index] = strconv.Itoa(index) + ".ts"
	}
	files[0], files[127], files[len(files)-1] = "bootstrap.ts", "missing.ts", "last.ts"
	matches := run.factFileMatcher(files)
	for _, file := range files {
		if matches(file) != (file == "bootstrap.ts" || file == "last.ts") {
			t.Fatalf("wrong verdict for %s", file)
		}
	}
}

func BenchmarkFactMatcher(b *testing.B) {
	run := sourceRun{host: factReader{source: strings.Repeat("const value = input.toString();\n", 128)}, components: &sharedmisc.ComponentScripts{}}
	files := make([]string, 4096)
	for index := range files {
		files[index] = strconv.Itoa(index) + ".ts"
	}
	files[len(files)-1] = "bootstrap.ts"
	b.ReportAllocs()
	for b.Loop() {
		if !run.factFileMatcher(files)("bootstrap.ts") {
			b.Fatal("missing project fact")
		}
	}
}
