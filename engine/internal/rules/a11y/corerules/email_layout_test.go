package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestExportedEmailRoles(t *testing.T) {
	const email = `<html><body><center class="wrapper" data-body-style="color:red" data-link-color="#000"><table role="content-container" class="outer">
	<tr><td role="modules-container">
	<table role="module" class="module" data-type="text" data-muid="a145c20e-a7ee-4412-8786-0e356e663bf1" data-mc-module-version="2020-01-01">
	<tbody><tr><td role="module-content">Welcome</td></tr></tbody></table>
	<table role="module" class="module" data-type="spacer" data-muid="c0666897-b61d-47f7-a1b0-e068dfe4113e">
	<tr><td role="module-content"></td></tr></table></td></tr></table></center></body></html>`
	const preheader = `<table class="module preheader preheader-hide" role="module" data-type="preheader"><tr><td role="module-content"></td></tr></table>`
	for _, sample := range []struct {
		name, source     string
		guided, ordinary int
	}{
		{"layout", email, 6, 0},
		{"preheader", strings.Replace(email, `role="modules-container">`, `role="modules-container">`+preheader, 1), 8, 0},
		{"preheader only", preheader, 0, 2},
		{"no module version", strings.Replace(email, "data-mc-module-version", "data-version", 1), 0, 6},
		{"ordinary wrapper", strings.Replace(email, "data-link-color", "data-color", 1), 0, 6},
		{"no module ids", strings.ReplaceAll(email, "data-muid", "data-id"), 0, 6},
		{"unrelated role", strings.Replace(email, "Welcome", `<span role="module">Welcome</span>`, 1), 6, 1},
		{"authored role", strings.Replace(email, "Welcome", `<table role="module"><tr><td role="module-content">Welcome</td></tr></table>`, 1), 6, 2},
		{"typo", strings.Replace(email, "module-content", "module-contnt", 1), 5, 1},
		{"invalid fallback", strings.Replace(email, "module-content", "module-content lnik", 1), 5, 1},
		{"other attribute", strings.Replace(email, "Welcome", `<span aria-blah="yes">Welcome</span>`, 1), 6, 1},
	} {
		t.Run(sample.name, func(t *testing.T) {
			document := template.TemplateDocument("letter.html", sample.source, template.DialectHTML, nil)
			var guided, ordinary int
			for _, finding := range CheckMarkupInFileSystem(nil, document) {
				if finding.RuleID() != "a11y-invalid-aria" {
					continue
				}
				if reason := finding.String("contextualReason"); reason != "" {
					t.Fatalf("exported layout still needs a visible warning, got %q", reason)
				}
				if strings.Contains(finding.String("message"), "email builder") {
					guided++
				} else {
					ordinary++
				}
			}
			if guided != sample.guided || ordinary != sample.ordinary {
				t.Errorf("got %d guided and %d ordinary, want %d and %d", guided, ordinary, sample.guided, sample.ordinary)
			}
		})
	}
}
