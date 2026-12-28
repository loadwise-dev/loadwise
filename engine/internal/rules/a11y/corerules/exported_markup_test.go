package corerules

import (
	"strings"
	"testing"
)

func TestExportedMarkupKeepsAuthoredFindings(t *testing.T) {
	const lang = "a11y-html-missing-lang"
	const alt = "a11y-img-missing-alt"
	const license = "/r/static/terms.html"
	const word = `<html><head><style>p.MsoNormal{} @page WordSection1{} div.WordSection1{page:WordSection1;}</style></head>
	<body lang="en"><div class="WordSection1"><p>Terms</p></div></body></html>`
	const demo = "/r/widgets/__demo__/export.html"
	const plot = `<img src="data:image/png;base64,example">`
	const notebook = `<html><head><script type="module" src="https://cdn.example/@marimo-team/islands@1/dist/main.js"></script></head>
	<body><marimo-island data-app-id="main" data-cell-id="abc" data-reactive="true">
	<marimo-cell-output></marimo-cell-output><marimo-cell-code hidden>value%20%3D%201</marimo-cell-code>
	</marimo-island><marimo-island data-app-id="main" data-cell-id="def" data-reactive="false">
	<marimo-cell-output>` + plot + `</marimo-cell-output></marimo-island></body></html>`
	for _, sample := range []struct {
		name, file, source, rule string
		contextual               bool
	}{
		{"Word export", license, word, lang, true},
		{"untagged body", license, strings.Replace(word, ` lang="en"`, "", 1), lang, false},
		{"copied paragraph", license, strings.Replace(word, "@page WordSection1", "", 1), lang, false},
		{"app shell", license, strings.Replace(word, "</body>", "<button>Buy</button></body>", 1), lang, false},
		{"authored footer", license, strings.Replace(word, "</body>", "<footer>Contact</footer></body>", 1), lang, false},
		{"nested form", license, strings.Replace(word, "</div>", "<form></form></div>", 1), lang, false},
		{"other warning", license, strings.Replace(word, "<p>", "<img src='a.jpg'><p>", 1), alt, false},
		{"notebook shell", demo, notebook, lang, true},
		{"notebook chart", demo, notebook, alt, true},
		{"article after notebook", demo, strings.Replace(notebook, "</body>", "<article>More</article></body>", 1), lang, false},
		{"form after notebook", demo, strings.Replace(notebook, "</body>", "<form><button>Buy</button></form></body>", 1), lang, false},
		{"text after notebook", demo, strings.Replace(notebook, "</body>", "Contact us</body>", 1), lang, false},
		{"text between cells", demo, strings.Replace(notebook, "</marimo-island>", "</marimo-island>More", 1), lang, false},
		{"plot before article", demo, strings.Replace(notebook, "</body>", "<article>More</article></body>", 1), alt, true},
		{"published notebook", "/r/public/__demo__/chart.html", notebook, alt, false},
		{"authored page", "/r/examples/app.html", notebook, lang, false},
		{"normal demo", demo, "<html><body>" + plot + "</body></html>", alt, false},
		{"embedded notebook", demo, strings.Replace(notebook, "<body>", "<body><h1>Report</h1>", 1), lang, false},
		{"missing runtime", demo, strings.Replace(notebook, "main.js", "other.js", 1), alt, false},
		{"no serialized cell", demo, strings.Replace(notebook, "code hidden", "code", 1), lang, false},
		{"linked asset", demo, strings.Replace(notebook, plot, "<img src='photo.jpg'>", 1), alt, false},
		{"outside cell", demo, strings.Replace(strings.Replace(notebook, plot, "", 1), "</body>", plot+"</body>", 1), alt, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			got := outcomeOf(sample.file, sample.source, sample.rule)
			if got == "none" || (got != "shown") != sample.contextual {
				t.Fatalf("got %q, want finding with contextual=%t", got, sample.contextual)
			}
		})
	}
}
