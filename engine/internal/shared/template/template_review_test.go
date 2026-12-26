package template

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

func TestCollectTemplateUrlsAcceptsSiblingNames(t *testing.T) {
	const source = "const component = {templateUrl: './view.html', styleUrl: './view.css'}"
	for _, file := range []string{"view.ts", `src\..\view.ts`, `C:\src\view.ts`, "/src/view.ts"} {
		styles := jskit.NewMap[string, bool]()
		CollectTemplateUrls(file, source, styles)
		if styled, found := styles.Get("view.html"); !found || !styled {
			t.Errorf("missing template styles for %q", file)
		}
	}
}

func TestVueClickCaptureKeepsCapturePhase(t *testing.T) {
	clickOf := func(source string) *MarkupAttribute {
		document := TemplateDocument("Panel.vue", source, DialectVue, nil)
		if len(document.Roots) != 1 {
			t.Fatalf("%s: roots %d", source, len(document.Roots))
		}
		for _, attribute := range document.Roots[0].Attributes {
			if attribute.Name == "onclick" {
				return attribute
			}
		}
		t.Fatalf("%s: missing onclick", source)
		return nil
	}
	for _, source := range []string{`<div @click.capture="track">x</div>`, `<div v-on:click.capture="track">x</div>`} {
		if click := clickOf(source); !click.CapturePhase {
			t.Errorf("%s: capturePhase = false", source)
		}
	}
	if clickOf(`<div @click="track">x</div>`).CapturePhase {
		t.Error("bubbling click must not set capturePhase")
	}
	prevented := clickOf(`<div @click.capture.prevent="track">x</div>`)
	if !prevented.CapturePhase || !prevented.PreventsDefault {
		t.Errorf("capture.prevent: capture=%v prevent=%v", prevented.CapturePhase, prevented.PreventsDefault)
	}
	guarded := clickOf(`<div @click.ctrl.capture.prevent="track">x</div>`)
	if !guarded.CapturePhase || guarded.PreventsDefault {
		t.Errorf("ctrl.capture.prevent: capture=%v prevent=%v", guarded.CapturePhase, guarded.PreventsDefault)
	}
}
