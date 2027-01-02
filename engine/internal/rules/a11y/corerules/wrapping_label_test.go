package corerules_test

import "testing"

func TestWrappingLabelWithExplicitTarget(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Page.tsx"
	const ruleID = "a11y-missing-form-label"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<label for="other">Name<input></label>`, 1},
		{html, `<label for="other">Name<input id="name"></label><input id="other">`, 1},
		{html, `<label for="other">Name<input id="name"></label><label for="name">Full name</label>`, 0},
		{html, `<label>Name<input></label>`, 0},
		{html, `<label for="name">Name<input id="name"></label>`, 0},
		{html, `<label for="na&#109;e">Name<input id="name"></label>`, 0},
		{jsx, `const Page = () => <label htmlFor="other">Name<input id="name" /></label>`, 1},
		{jsx, `const Page = () => <label htmlFor={target}>Name<input id="name" /></label>`, 0},
		{jsx, `const Page = () => <label htmlFor="name">Name<input id={target} /></label>`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}
