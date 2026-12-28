package corerules_test

import "testing"

func TestJSXAttributeLiterals(t *testing.T) {
	const page = "/app/src/Page.tsx"
	const buttonType = "a11y-button-missing-type"
	const hiddenFocus = "a11y-aria-hidden-focus"
	const tabOrder = "a11y-positive-tabindex"
	const missingLabel = "a11y-missing-form-label"
	for _, example := range []struct {
		markup string
		ruleID string
		want   int
	}{
		{`<button aria-hidden={true as const}>Open</button>`, hiddenFocus, 1},
		{`<button aria-hidden={false as const}>Open</button>`, hiddenFocus, 0},
		{`<button tabIndex={2 satisfies number}>Open</button>`, tabOrder, 1},
		{`<button tabIndex={index as number}>Open</button>`, tabOrder, 0},
		{`<input hidden={false as const} />`, missingLabel, 1},
		{`<input hidden={0} />`, missingLabel, 1},
		{`<input hidden="" />`, missingLabel, 1},
		{`<input hidden />`, missingLabel, 0},
		{`<input aria-label={0} />`, missingLabel, 0},
		{`<form><button disabled={0} onClick={open}>Open</button></form>`, buttonType, 1},
		{`<form><button disabled="0" onClick={open}>Open</button></form>`, buttonType, 0},
	} {
		source := "export const Page = () => " + example.markup
		if got := countFindings(map[string]string{page: source}, page, example.ruleID); got != example.want {
			t.Errorf("%s: got %d %s findings, want %d", example.markup, got, example.ruleID, example.want)
		}
	}
}
