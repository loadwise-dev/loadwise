package coreautofocus

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestTypeDocDeclarationHeading(t *testing.T) {
	const declaration = `<div class="tsd-type-declaration"><h4>Type declaration</h4><ul class="tsd-parameters"></ul></div>`
	const footer = `<footer><p class="tsd-generator">Generated using <a href="https://typedoc.org/" target="_blank">TypeDoc</a></p></footer>`
	for _, test := range []struct {
		name       string
		section    string
		credit     string
		contextual bool
	}{
		{"generated declaration", declaration, footer, true},
		{"no credit", declaration, "", false},
		{"commented credit", declaration, "<!--" + footer + "-->", false},
		{"ordinary link", declaration, `<footer><a href="https://typedoc.org/">TypeDoc</a></footer>`, false},
		{"other generator", declaration, strings.Replace(footer, "typedoc.org", "example.org", 1), false},
		{"ordinary heading", "<h4>Type declaration</h4>", footer, false},
		{"author heading", strings.Replace(declaration, "Type declaration", "My notes", 1), footer, false},
		{"missing list", strings.Replace(declaration, "tsd-parameters", "notes", 1), footer, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			page := "<html><body><h1>Overview</h1>" + test.section + "<h2>Notes</h2><h5>Details</h5>" + test.credit + "</body></html>"
			document := template.TemplateDocument("index.html", page, template.DialectHTML, nil)
			findings := SkippedHeadingFindings(document, document.Roots[0])
			if len(findings) != 2 {
				t.Fatalf("want both gaps in all findings, got %d", len(findings))
			}
			if reason := findings[0].String("contextualReason"); strings.Contains(reason, "TypeDoc") != test.contextual {
				t.Errorf("unexpected declaration reason %q", reason)
			}
			if reason := findings[1].String("contextualReason"); reason != "" {
				t.Errorf("ordinary heading in the same file must stay visible, got %q", reason)
			}
		})
	}
}
