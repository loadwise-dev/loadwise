package coreautofocus

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestHeadingAfterARegisteredVueComponent(t *testing.T) {
	const script = "<script>\nimport Chart from './Chart.vue'\n</script>"
	for name, sample := range map[string]struct {
		body     string
		findings int
	}{
		"renders its own content":  {`<h2>a</h2><chart></chart><h4>b</h4>`, 0},
		"wraps the content shown":  {`<h2>a</h2><chart><p>x</p></chart><h4>b</h4>`, 1},
		"a tag nothing registered": {`<h2>a</h2><graph></graph><h4>b</h4>`, 1},
	} {
		source := "<template><div>" + sample.body + "</div></template>\n" + script
		document := template.TemplateDocument("Board.vue", source, template.DialectVue, nil)
		found := 0
		for _, root := range document.Roots {
			found += len(SkippedHeadingFindings(document, root))
		}
		if found != sample.findings {
			t.Errorf("%s: %d findings, want %d", name, found, sample.findings)
		}
	}
}
