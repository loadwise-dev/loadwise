package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestTypeDocTheme(t *testing.T) {
	const head = `<!DOCTYPE html><html class="default" lang="en" data-base="../"><head>` +
		`<script async src="../assets/search.js" id="tsd-search-script"></script>` +
		`<script async src="../assets/navigation.js" id="tsd-nav-script"></script></head>`
	const dialog = `<dialog id="tsd-search" aria-label="Search"><input role="combobox" id="tsd-search-input" aria-controls="tsd-search-results" aria-autocomplete="list" aria-expanded="true" autocapitalize="off" autocomplete="off" placeholder="Search the docs" maxLength="100"/><ul role="listbox" id="tsd-search-results"></ul></dialog>`
	const toolbar = `<header class="tsd-page-toolbar"><div class="tsd-toolbar-contents container">` + dialog + `</div></header>`
	const index = `<details class="tsd-index-content tsd-accordion"><summary class="tsd-accordion-summary tsd-index-summary"><svg></svg><h5 class="tsd-index-heading uppercase">Index</h5></summary></details>`
	const settings = `<div class="tsd-navigation settings"><details class="tsd-accordion"><summary class="tsd-accordion-summary"><svg></svg><h3>Settings</h3></summary></details></div>`
	const declaration = `<div class="tsd-type-declaration"><h4>Type Declaration</h4><ul class="tsd-parameters"></ul></div>`
	const signature = `<section class="tsd-panel"><h4 class="tsd-before-signature">Indexable</h4><ul class="tsd-signatures"></ul></section>`
	const returns = `<div class="tsd-description"><h4 class="tsd-returns-title">Returns <span class="tsd-signature-type">string</span></h4></div>`
	const tag = `<div class="tsd-comment tsd-typography"><div class="tsd-tag-example"><h4 class="tsd-anchor-link" id="example">Example<a href="#example" aria-label="Permalink" class="tsd-anchor-icon"></a></h4></div></div>`
	const headingRule = "a11y-heading-level-skipped"
	const labelRule = "a11y-missing-form-label"
	const page = head + `<body><script>window.app?.showPage()</script>` + toolbar + "<h1>API</h1>"
	const end = `<label for="tsd-theme">Theme</label><select id="tsd-theme"></select><footer></footer></body></html>`
	atRoot := strings.ReplaceAll(strings.Replace(page, `data-base="../"`, `data-base="./"`, 1), "../assets/", "assets/")
	if reasons := reasonsOf(labelRule, atRoot+end); len(reasons) != 1 || !strings.Contains(reasons[0], "TypeDoc") {
		t.Errorf("search at documentation root: got %q", reasons)
	}
	editable := page + declaration + `{% if signed_in %}<button tabindex="2">{{ account.name }}</button>{% endif %}` + end
	document := template.TemplateDocument("/work/site/page.html", editable, template.DialectHTML, nil)
	if len(typeDocThemePositions(document)) != 0 {
		t.Error("a server-side template is editable source")
	}
	for _, sample := range []struct {
		name, body string
		contextual bool
	}{
		{"declaration", declaration, true},
		{"index", index, true},
		{"settings", settings, true},
		{"signature", signature, true},
		{"parameters", `<div class="tsd-parameters"><h4 class="tsd-parameters-title">Parameters</h4><ul class="tsd-parameter-list"></ul></div>`, true},
		{"type parameters", `<section class="tsd-panel"><h4>Type Parameters</h4><ul class="tsd-type-parameter-list"></ul></section>`, true},
		{"hierarchy", `<section class="tsd-panel tsd-hierarchy"><h4>Hierarchy</h4><ul class="tsd-hierarchy"></ul></section>`, true},
		{"linked hierarchy", `<section class="tsd-panel tsd-hierarchy"><h4>Hierarchy (<a href="../hierarchy.html#Item">View Summary</a>)</h4><ul class="tsd-hierarchy"></ul></section>`, true},
		{"returns", returns, true},
		{"tag", tag, true},
		{"author heading", `<div class="tsd-comment tsd-typography"><h4>Important</h4></div>`, false},
		{"author example", `<div class="tsd-comment tsd-typography">` + declaration + `</div>`, false},
		{"ordinary list", strings.Replace(declaration, "tsd-parameters", "notes", 1), false},
		{"custom settings", strings.Replace(settings, "Settings", "User preferences", 1), false},
		{"custom index", strings.Replace(index, "Index", "Our overview", 1), false},
		{"custom returns", strings.Replace(returns, "tsd-signature-type", "notes", 1), false},
		{"custom tag", strings.Replace(tag, "tsd-anchor-icon", "notes", 1), false},
	} {
		reasons := reasonsOf(headingRule, page+sample.body+end)
		if len(reasons) != 1 || strings.Contains(reasons[0], "TypeDoc") != sample.contextual {
			t.Errorf("%s: reasons %q, want TypeDoc=%v", sample.name, reasons, sample.contextual)
		}
	}

	for _, other := range []string{
		strings.Replace(atRoot, `data-base="./"`, "", 1),
		strings.Replace(page, "tsd-nav-script", "navigation", 1),
		strings.Replace(page, "assets/search.js", "assets/demo.js", 1),
		strings.Replace(page, "tsd-page-toolbar", "my-toolbar", 1),
		page + "<!-- Modified by our team for billing -->",
	} {
		for _, rule := range []string{headingRule, labelRule} {
			if reasons := reasonsOf(rule, other+declaration+end); len(reasons) != 1 || reasons[0] != "" {
				t.Errorf("custom page %s: got %q", rule, reasons)
			}
		}
	}
	for _, control := range []string{
		`<input placeholder="Your email"/>`, dialog, strings.Replace(dialog, "tsd-search-results", "products", 1),
	} {
		reasons := reasonsOf(labelRule, page+control+end)
		if len(reasons) != 2 || !strings.Contains(reasons[0], "TypeDoc") || reasons[1] != "" {
			t.Errorf("%s: got %q, want just the toolbar search contextual", control, reasons)
		}
	}
}
