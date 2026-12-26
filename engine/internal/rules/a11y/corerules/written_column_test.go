package corerules_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// Columns count UTF-16 units, so text before an attribute that takes more bytes than units must not shift the read.
func TestAnAttributeIsReadAfterNonASCIIText(t *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"},
		"export const Row = () => <p title=\"é中😀é中😀\"><button className={cn('hidden')} /></p>;", core.ScriptKindTSX)
	if rules := reportedRules(a11ycore.JSXDocument(file, "row.tsx"), nil); slices.Contains(rules, "a11y-button-missing-name") {
		t.Errorf("the hidden button was reported: %v", rules)
	}
	const source = `<p title="é中😀é中😀"><span on:click={() => input.focus()}><input /></span></p>`
	document := template.TemplateDocument("row.svelte", source, template.DialectSvelte, nil)
	if got := clickableVerdict(document); got != "contextual" {
		t.Errorf("Svelte handler after non-ASCII text: %s", got)
	}
}
