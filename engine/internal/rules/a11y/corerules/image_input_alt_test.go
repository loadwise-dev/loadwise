package corerules_test

import "testing"

func TestImageInputAlternativeText(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Page.tsx"
	const ruleID = "a11y-img-missing-alt"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<input type="image" src="submit.png" alt=" ">`, 1},
		{html, `<input type="image" src="submit.png" alt="&#32;">`, 1},
		{html, `<input type="image" src="submit.png" alt=" &nbsp;&#x09;">`, 1},
		{html, `<input type="image" src="submit.png" alt="&#83;end">`, 0},
		{html, `<input type="image" src="submit.png" alt="&amp;#32;">`, 0},
		{html, `<input type="image" src="submit.png" alt="&#32;" aria-label="Submit">`, 0},
		{html, `<img src="decoration.png" alt="">`, 0},
		{jsx, `const Page = () => <input type="image" src="submit.png" alt={"&#32;"} />`, 0},
		{jsx, `const Page = () => <input type="image" src="submit.png" alt={action} />`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}
