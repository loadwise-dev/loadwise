package a11ycore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
)

func TestOnlyGlobalUndefinedLeavesMarkupEmpty(t *testing.T) {
	const path = "/repo/Screen.tsx"
	for _, example := range []struct {
		markup, ruleID string
	}{
		{`<button>{undefined}</button>`, "a11y-button-missing-name"},
		{`<button children={undefined}/>`, "a11y-button-missing-name"},
		{`<svg role="img"><title>{undefined}</title></svg>`, "a11y-svg-image-missing-name"},
		{`<html lang={undefined}><body>Article</body></html>`, "a11y-html-missing-lang"},
		{`<form><button onClick={save} type={undefined}>Save</button></form>`, "a11y-button-missing-type"},
		{`<div role="checkbox" aria-checked={undefined}/>`, "a11y-aria-role-missing-checked"},
		{`<input name="email" type="email" autoComplete={undefined}/>`, "a11y-input-missing-autocomplete"},
	} {
		for _, parameters := range []string{"()", "(undefined)"} {
			source := "export const Page = " + parameters + " => " + example.markup
			document := clickDocument(t, path, source)
			found := false
			for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
				if finding.RuleID() == example.ruleID {
					found = true
					break
				}
			}
			if want := parameters == "()"; found != want {
				t.Errorf("%s: %s present = %v, want %v", source, example.ruleID, found, want)
			}
		}
	}
}
