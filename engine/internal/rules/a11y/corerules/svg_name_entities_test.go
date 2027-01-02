package corerules_test

import "testing"

func TestSvgImageNameCharacterReferences(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Chart.tsx"
	const ruleID = "a11y-svg-image-missing-name"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<svg role="img" aria-label="&#32;"></svg>`, 1},
		{html, `<svg role="img" aria-label=" &nbsp;&#x09;&emsp;"></svg>`, 1},
		{html, `<svg role="img" title="&Tab;"></svg>`, 1},
		{html, `<svg role="img"><title>&#160;</title></svg>`, 1},
		{html, `<svg role="img" aria-label="&#83;ales"></svg>`, 0},
		{html, `<svg role="img" aria-label="&amp;#32;"></svg>`, 0},
		{html, `<svg role="img"><title>&amp;nbsp;</title></svg>`, 0},
		{html, `<svg role="img" aria-label="&#32;"><title>Sales</title></svg>`, 0},
		{jsx, `const Chart = () => <svg role="img" aria-label={"&#32;"} />`, 0},
		{jsx, `const Chart = () => <svg role="img" aria-label={label} />`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}

func TestEncodedNamesForOtherHtmlControls(t *testing.T) {
	const page = "/app/index.html"
	for _, example := range []struct {
		ruleID, source string
		want           int
	}{
		{"a11y-missing-form-label", `<input aria-label="&#32;">`, 1},
		{"a11y-img-missing-alt", `<img src="logo.png" title="&nbsp;">`, 1},
		{"a11y-data-table-missing-headers", `<table aria-label="&amp;#32;"><tr><td>A</td><td>B</td></tr><tr><td>1</td><td>2</td></tr></table>`, 1},
	} {
		if got := countFindings(map[string]string{page: example.source}, page, example.ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}
