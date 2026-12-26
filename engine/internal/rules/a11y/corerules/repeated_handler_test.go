package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestAWrapperThatRepeatsAControlsHandlerIsContextual(t *testing.T) {
	for source, want := range map[string]string{
		`<div onClick={onSelect}><Checkbox onClick={onSelect} aria-label="Select" /></div>`:              "contextual",
		`<div onClick={() => close(false)}><p><button onClick={() => close(false)}>x</button></p></div>`: "contextual",
		`<div onClick={onSelect}><input type="radio" onChange={(onSelect)} /></div>`:                     "contextual",
		`<div onClick={onSelect}><Checkbox checked={on} /></div>`:                                        "contextual",
		`<div onClick={onSelect}><Checkbox onClick={onOther} /></div>`:                                   "shown",
		`<div onClick={onSelect}><Checkbox onClick={onSelect} disabled={busy} /></div>`:                  "shown",
		`<div onClick={onSelect}><PageOptions onClick={onSelect} /></div>`:                               "shown",
		`<div onClick={onSelect}><span onClick={onSelect}>x</span></div>`:                                "shown",
		`<div onClick={onSelect}>{open && <button onClick={onSelect}>x</button>}</div>`:                  "shown",
		`<div onClick={onSelect}><div hidden><button onClick={onSelect}>x</button></div></div>`:          "shown",
		`<div onClick={onSelect}><button onClick={onSelect} {...rest}>x</button></div>`:                  "shown",
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"},
			"export const Row = () => "+source+";", core.ScriptKindTSX)
		got := "none"
		// The wrapper starts ahead of the elements inside it.
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, a11ycore.JSXDocument(file, "row.tsx")) {
			if finding.RuleID() != "a11y-clickable-non-interactive" || finding.Column() != 26 {
				continue
			}
			got = "shown"
			if finding.String("contextualReason") != "" {
				got = "contextual"
			}
		}
		if got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}
