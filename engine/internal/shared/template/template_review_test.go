package template

import (
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func firstObjectLiteral(t *testing.T, text string) *ast.Node {
	t.Helper()
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/options.ts", Path: "/options.ts"}, text, core.ScriptKindTS)
	var found *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found == nil && ast.IsObjectLiteralExpression(node) {
			found = node
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	if found == nil {
		t.Fatal("no object literal")
	}
	return found
}

// The TS `some` callback of a spread answers for that property only, so a later `styles` still counts.
func TestHasComponentStylesReadsPropertiesAfterAnObjectSpread(t *testing.T) {
	cases := map[string]bool{
		"x = { ...{ a: 1 }, styles: 'p {}' };":     true,
		"x = { ...{ a: 1 }, styles: '' };":         false,
		"x = { ...{ styles: 'p {}' }, a: 1 };":     true,
		"x = { ...other, a: 1 };":                  true,
		"x = { ...{ a: 1 }, styleUrl: null };":     false,
		"x = { ...{ a: 1 }, 'styleUrls': ['a'] };": true,
	}
	for text, expected := range cases {
		if got := HasComponentStyles(firstObjectLiteral(t, text)); got != expected {
			t.Errorf("%s: got %v, want %v", text, got, expected)
		}
	}
}

// An attribute named `[` or `(` both starts and ends the Angular binding pattern; the TS slice(1, -1) gives "".
func TestSingleBracketAttributeNamesDoNotPanic(t *testing.T) {
	for _, dialect := range []TemplateDialect{DialectAngular, DialectHTML} {
		for _, text := range []string{"<div [>x</div>", "<div (>x</div>", "<div []>x</div>", "<div ()>x</div>"} {
			document := TemplateDocument("a.html", text, dialect, nil)
			if len(document.Roots) != 1 {
				t.Errorf("%s %s: got %d roots", dialect, text, len(document.Roots))
			}
		}
	}
}
