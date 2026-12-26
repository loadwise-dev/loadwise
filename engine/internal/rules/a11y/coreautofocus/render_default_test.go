package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestForwardedRenderButton(t *testing.T) {
	const start = `function Card({render = <button type="button" />, ...props}) { return (`
	for _, sample := range []struct {
		body string
		warn bool
	}{
		{`<Row {...props} render={render}><Title>Save</Title></Row>`, false},
		{`<Row {...props} render={render}><Icon/><Content><Name /></Content></Row>`, false},
		{`<Row render={render}>Save</Row>`, false},
		{`<Row render={render}/>`, true},
		{`<Row render={render}>  </Row>`, true},
		{`<Row render={render}><svg><path /></svg></Row>`, true},
		{`<Row render={render}><Title aria-hidden>Save</Title></Row>`, true},
		{`<Row render={render}><Content> </Content></Row>`, true},
		{`<Row render={render}><Content>{render}</Content></Row>`, true},
		{`<Row render={render}>{render}</Row>`, true},
		{`<Row render={render} {...props}>Save</Row>`, true},
		{`<Row render={other}>{render}</Row>`, true},
		{`<Row control={render}>Save</Row>`, true},
		{`<div render={render}>Save</div>`, true},
		{`render`, true},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/card.tsx"}, start+sample.body+")}", core.ScriptKindTSX)
		document := a11ycore.JSXDocument(file, "card.tsx")
		var warned bool
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-button-missing-name" {
				warned = true
			}
		}
		if warned != sample.warn {
			t.Errorf("%s: warning=%v, want %v", sample.body, warned, sample.warn)
		}
	}
}

// An elided array binding such as `[, setOpen]` has no name.
func TestRenderSlotWithElidedBinding(t *testing.T) {
	const text = `function Panel() { const [, setOpen] = useState(false); return <button type="button" onClick={() => setOpen(true)} />; }`
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/panel.tsx"}, text, core.ScriptKindTSX)
	document := a11ycore.JSXDocument(file, "panel.tsx")
	findings := corerules.CheckMarkupInFileSystem(nil, document)
	if len(findings) != 1 || findings[0].RuleID() != "a11y-button-missing-name" {
		t.Errorf("findings = %v, want one unnamed button", findings)
	}
}
