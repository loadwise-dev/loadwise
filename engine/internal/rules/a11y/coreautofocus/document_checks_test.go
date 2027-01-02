package coreautofocus

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func BenchmarkSvgTitleFromCaller(b *testing.B) {
	const selfClosing = `<svg role="img" />`
	const paired = `<svg role="img"></svg>`
	const wrapper = `<svg role="img">{children}</svg>`
	for _, shape := range []struct {
		name        string
		icons       []string
		callerIndex int
	}{
		{"self-closing", []string{selfClosing}, -1},
		{"paired", []string{paired}, -1},
		{"mixed", []string{paired, selfClosing, selfClosing, wrapper}, 3},
	} {
		for _, layout := range []struct{ name, separator string }{{"single-line", ""}, {"multi-line", "\n"}} {
			for _, count := range []int{1000, 2000, 4000} {
				b.Run(fmt.Sprintf("%s/%s/%d", shape.name, layout.name, count), func(b *testing.B) {
					group := strings.Join(shape.icons, layout.separator) + layout.separator
					source := strings.Repeat(group, count/len(shape.icons))
					icons := template.TemplateDocument("icons.html", source, template.DialectHTML, nil).Roots
					if len(icons) != count {
						b.Fatalf("got %d icons, want %d", len(icons), count)
					}
					b.SetBytes(int64(len(source)))
					b.ReportAllocs()
					for b.Loop() {
						// Reuse the parsed positions, but charge every document for initializing its caches.
						document := &template.MarkupDocument{Text: source, Roots: icons}
						for index, icon := range icons {
							want := index%len(shape.icons) == shape.callerIndex
							if takesTitleFromCaller(icon, document) != want {
								b.Fatalf("icon %d: expected caller content %v", index, want)
							}
						}
					}
				})
			}
		}
	}
}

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
