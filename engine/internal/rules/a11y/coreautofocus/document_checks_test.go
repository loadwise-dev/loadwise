package coreautofocus

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func BenchmarkDocumentChecks(b *testing.B) {
	const articleCount = 1000
	body := strings.Repeat(`<article><h3>Workshop</h3><p>Doors open at nine.</p></article>`, articleCount)
	for _, example := range []struct {
		name, head string
	}{
		{"static", "<title>Schedule</title>"},
		{"scripted", `<script src="/site.js"></script><link rel="stylesheet" href="/site.css">`},
	} {
		b.Run(example.name, func(b *testing.B) {
			source := "<html><head>" + example.head + "</head><body>" + body + "</body></html>"
			document := template.TemplateDocument("index.html", source, template.DialectHTML, nil)
			b.ReportAllocs()
			for b.Loop() {
				IndexCompleteDocumentIds(document, false)
				HasDocumentStylesheet(document)
				HasPageScriptingOrStyles(document)
				CompetingAutofocusFindings(document)
			}
		})
	}
}
