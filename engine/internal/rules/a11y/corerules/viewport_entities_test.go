package corerules_test

import "testing"

func TestViewportHtmlCharacterReferences(t *testing.T) {
	const page = "/app/index.html"
	const ruleID = "a11y-viewport-zoom-disabled"
	for _, example := range []struct {
		markup string
		want   int
	}{
		{`<meta name="viewport" content="maximum-scale=&#49;">`, 1},
		{`<meta name="viewport" content="maximum-scale=1&#48;">`, 0},
		{`<meta name="view&#112;ort" content="user-scalable&#61;no">`, 1},
		{`<meta name="viewport" content="user-scalable=&amp;#48;">`, 0},
		{`<meta name="viewport" content="user-scalable=no&#44;user-scalable=yes">`, 0},
	} {
		if got := countFindings(map[string]string{page: example.markup}, page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.markup, got, example.want)
		}
	}
}

func TestEncodedReplacementViewport(t *testing.T) {
	const page = "/app/index.html"
	const markup = `<head><meta name="viewport" content="maximum-scale=1"><meta name="view&#112;ort" content="width&#61;device-width"></head>`
	expectContext(t, map[string]string{page: markup}, page, "a11y-viewport-zoom-disabled", true)
}

func TestViewportExpressionRetainsLiteralReferences(t *testing.T) {
	const page = "/app/Page.tsx"
	const source = `export const Page = () => <meta name="viewport" content={"user-scalable=&#48;"} />`
	if got := countFindings(map[string]string{page: source}, page, "a11y-viewport-zoom-disabled"); got != 0 {
		t.Errorf("literal JSX expression produced %d findings", got)
	}
}
