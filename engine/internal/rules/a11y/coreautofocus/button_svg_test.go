package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestButtonWithInlineSVG(t *testing.T) {
	check := func(document *template.MarkupDocument, want bool) {
		t.Helper()
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-button-missing-name" {
				if !want {
					t.Errorf("unexpected warning for %s %s", document.File, document.Text)
				}
				return
			}
		}
		if want {
			t.Errorf("missing warning for %s %s", document.File, document.Text)
		}
	}
	checkJSX := func(source string, want bool) {
		t.Helper()
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/controls.tsx"}, source, core.ScriptKindTSX)
		check(a11ycore.JSXDocument(file, "controls.tsx"), want)
	}
	for _, sample := range []struct {
		source string
		want   bool
	}{
		{`<button><svg><path d="M0 0" /></svg></button>`, true},
		{`<button><svg><g><circle /><path /></g></svg></button>`, true},
		{`<button aria-label="Copy"><svg><path /></svg></button>`, false},
		{`<button><svg><title>Copy</title><path /></svg></button>`, false},
		{`<button><svg><text>Copy</text></svg></button>`, false},
		{`<button><svg aria-label="Copy"><path /></svg></button>`, false},
		{`<button><svg><g aria-label="Copy"><path /></g></svg></button>`, false},
		{`<button><svg><use href="#copy" /></svg></button>`, false},
		{`<button><svg><path /></svg><span class="sr-only">Copy</span></button>`, false},
	} {
		check(template.TemplateDocument("controls.html", sample.source, template.DialectHTML, nil), sample.want)
		checkJSX(sample.source, sample.want)
	}
	checkJSX(`<button><svg {...iconProps}><path /></svg></button>`, false)
	checkJSX(`<button><svg><g>{graphic}</g></svg></button>`, false)
	checkJSX(`<button><svg aria-labelledby={labelId}><path /></svg></button>`, false)
	checkJSX(`<button><svg><Icon /></svg></button>`, false)
	const icon = `<button><svg><path /></svg></button>`
	check(template.TemplateDocument("controls.vue", icon, template.DialectVue, nil), true)
	check(template.TemplateDocument("controls.svelte", icon, template.DialectSvelte, nil), true)
	check(template.TemplateDocument("controls.component.html", icon, template.DialectAngular, nil), true)
}
