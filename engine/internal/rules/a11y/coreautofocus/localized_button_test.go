package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestButtonNeedsMatchingLocalTranslation(t *testing.T) {
	const catalog = "tasks.start = Begin work\ntasks.cancel = Cancel"
	for _, sample := range []struct {
		key, translations string
		contextual        bool
	}{
		{"tasks.start", catalog, true},
		{"tasks.cancel", catalog, true},
		{"tasks.pause", catalog, false},
		{"tasks.start", "# tasks.start = Go", false},
		{"tasks.start", "tasks.start =   ", false},
		{"tasks.start", "tasks.start = <i></i>", false},
		{"tasks.start", "", false},
		{"other.start", catalog, false},
		{"start", catalog, false},
	} {
		const name = "/app/templates/dashboard.html"
		source := `<button data-localize="` + sample.key + `"></button>`
		files := vfstest.FromMap(map[string]string{
			name:                                 source,
			"/app/localization/tasks.properties": sample.translations,
		}, true)
		document := template.TemplateDocument(name, source, template.DialectHTML, nil)
		found := false
		for _, finding := range corerules.CheckMarkupInFileSystem(files, document) {
			if finding.RuleID() == "a11y-button-missing-name" {
				found = true
				if (finding.String("contextualReason") != "") != sample.contextual {
					t.Errorf("unexpected context for %s with %q", source, sample.translations)
				}
			}
		}
		if !found {
			t.Errorf("lost button finding for %s", source)
		}
	}
}
