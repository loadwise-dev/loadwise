package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func reasonsOf(rule, page string) []string {
	document := template.TemplateDocument("/work/site/page.html", page, template.DialectHTML, nil)
	var reasons []string
	for _, finding := range CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == rule {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	return reasons
}

func TestGeneratedDocumentationLayoutIsContext(t *testing.T) {
	const protocol = `<html><head><title>Protocol Documentation</title></head><body>` +
		`<div class="file-heading"><h2 id="a.proto">a</h2></div><h2 id="scalar-value-types">Types</h2></body></html>`
	const graphql = `<html><body><div id="sidebar"><ul class="menu-root"></ul></div><div id="mobile-header">` +
		`<a class="menu-button" onclick="document.body.classList.toggle('sidebar-open')">Menu</a></div></body></html>`
	for _, sample := range []struct {
		rule, page string
		contextual bool
	}{
		{"a11y-html-missing-lang", protocol, true},
		{"a11y-html-missing-lang", strings.Replace(protocol, `id="scalar-value-types"`, `id="types"`, 1), false},
		{"a11y-placeholder-link-action", graphql, true},
		{"a11y-html-missing-lang", strings.Replace(protocol, `<body>`, `<body>{{range .Files}}{{.Name}}{{end}}`, 1), false},
		{"a11y-html-missing-lang", strings.Replace(graphql, `</body>`, `<p>{{ .Title }}</p></body>`, 1), false},
		{"a11y-placeholder-link-action", strings.Replace(graphql, `class="menu-root"`, `class="menu"`, 1), false},
	} {
		if reasons := reasonsOf(sample.rule, sample.page); len(reasons) != 1 || (reasons[0] != "") != sample.contextual {
			t.Errorf("%s %s: got %q, want contextual=%v", sample.rule, sample.page, reasons, sample.contextual)
		}
	}
}

func TestPdfViewerUpstreamZoom(t *testing.T) {
	const viewer = `<!doctype html><html dir="ltr" mozdisallowselectionprint><head><title>PDF.js viewer</title>` +
		`<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1"></head><body>` +
		`<div id="outerContainer"><div id="mainContainer"><div id="toolbarContainer"></div><div id="secondaryToolbar"></div>` +
		`<div id="findbar"></div><div id="viewerContainer"></div></div></div><div id="printContainer"></div></body></html>`
	retitled := strings.Replace(viewer, "PDF.js viewer", "Ledger reader", 1)
	stricter := strings.Replace(viewer, "maximum-scale=1", "user-scalable=no", 1)
	for _, sample := range []struct {
		rule, page string
		contextual bool
	}{
		{"a11y-html-missing-lang", viewer, false},
		{"a11y-viewport-zoom-disabled", viewer, true},
		{"a11y-html-missing-lang", retitled, false},
		{"a11y-viewport-zoom-disabled", retitled, false},
		{"a11y-viewport-zoom-disabled", stricter, false},
		{"a11y-viewport-zoom-disabled", strings.Replace(stricter, `</title>`, `</title><!-- content="width=device-width, initial-scale=1, maximum-scale=1" -->`, 1), false},
	} {
		if reasons := reasonsOf(sample.rule, sample.page); len(reasons) != 1 || (reasons[0] != "") != sample.contextual {
			t.Errorf("%s: got %q, want contextual=%v", sample.rule, reasons, sample.contextual)
		}
	}
}
