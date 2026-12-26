package engine

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// A panicking rule costs its analyzer one file, never the report of the others.
func TestAnalyzerPanicSkipsOnlyThatFile(t *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, "a()\n", core.ScriptKindTS)
	analyzer := &rule.Analyzer{Pillar: "perf", AnalyzeFile: func(*rule.Context) { panic("broken rule") }}
	findings, failure := analyzeFile(analyzer, &rule.Scan{}, &rule.Program{Scan: &rule.Scan{}}, file)
	if failure != "broken rule" || findings != nil {
		t.Fatalf("findings %v, failure %q", findings, failure)
	}
}
