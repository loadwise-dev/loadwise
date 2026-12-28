package frontend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// The candidates are what the TypeScript angularTrackingCandidate returned.
func TestAngularTrackingCandidateMatchesTypeScript(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "helpers", "angular-candidates.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded []struct {
		Template, Expression string
		Candidate            *struct {
			List, Property, Separator string
			End                       int
		}
	}
	if err := json.Unmarshal(text, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, recording := range recorded {
		got := angularTrackingCandidateOf(recording.Template, recording.Expression)
		want := recording.Candidate
		if (got == nil) != (want == nil) {
			t.Errorf("%q: candidate %v, want %v", recording.Template, got, want)
			continue
		}
		if got != nil && (got.list != want.List || got.property != want.Property || got.separator != want.Separator ||
			got.end != want.End) {
			t.Errorf("%q: candidate %+v, want %+v", recording.Template, *got, *want)
		}
	}
}

func TestAngularTrackingFixUnterminatedLiteral(t *testing.T) {
	const text = "@Component({ template: \""
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/view.ts", Path: "/view.ts"}, text, core.ScriptKindTS)
	var literal *ast.Node
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsStringLiteralLike(node) {
			literal = node
		}
		return node.ForEachChild(visit)
	}
	visit(source.AsNode())
	if literal == nil {
		t.Fatal("expected unterminated string literal node")
	}
	finding := jsv.NewObject()
	finding.Set("file", "view.ts")
	evidence := jsv.NewObject()
	evidence.Set("expression", "item of items")
	finding.Set("angularTracking", evidence)
	input := sitefix.Input{
		Node:    literal,
		File:    &sitefix.File{Source: source, Text: text},
		Finding: finding,
	}
	if got := angularTrackingFix(input); got != nil {
		t.Fatalf("expected nil for unterminated 1-char literal, got %v", got)
	}
}
