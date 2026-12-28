package a11ycore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// A Windows checkout ends its lines with CRLF, which a template literal cooks to LF. Rules must still read what the
// source writes at the positions the elements report.
func TestInlineTemplateKeepsWrittenValues(t *testing.T) {
	for _, test := range []struct{ name, source string }{
		{"line feeds", "const before = 1;\nconst view = `\n<p>é</p>\n<button (click)=\"save()\">Save</button>\n`;\n"},
		{"Windows line endings", "const before = 1;\r\nconst view = `\r\n<p>é</p>\r\n<button (click)=\"save()\">Save</button>\r\n`;\r\n"},
		{"an escape before the element", "const before = 1;\nconst view = `\n<p>\\`é</p>\n<button (click)=\"save()\">Save</button>\n`;\n"},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/view.ts", Path: tspath.Path("/view.ts")}, test.source, core.ScriptKindTS)
		var literal *ast.Node
		var visit func(*ast.Node) bool
		visit = func(node *ast.Node) bool {
			if ast.IsStringLiteralLike(node) {
				literal = node
			}
			return node.ForEachChild(visit)
		}
		visit(source.AsNode())
		document := angularLiteralDocument("view.ts", source, literal)
		button := document.Roots[len(document.Roots)-1]
		for _, element := range template.WalkElements(document.Roots) {
			if element.TagName == "button" {
				button = element
			}
		}
		if written := template.WrittenValue(document, button.Attributes[0]); written != "save()" || button.Line != 4 {
			t.Errorf("%s: line %d, written value %q", test.name, button.Line, written)
		}
	}
}

func TestAngularLiteralDocumentUnterminatedQuote(t *testing.T) {
	source := parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: "/view.ts", Path: tspath.Path("/view.ts")},
		`@Component({ template: "`,
		core.ScriptKindTS,
	)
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
	if got := angularLiteralDocument("view.ts", source, literal); got != nil {
		t.Fatalf("expected nil for unterminated 1-char literal, got %v", got)
	}
}
