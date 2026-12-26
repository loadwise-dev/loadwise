package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func checkMessage(t *testing.T, source, ruleID, want string) {
	t.Helper()
	const page = "/p/src/page.html"
	project := vfstest.FromMap(map[string]any{page: source}, true)
	seen := 0
	for _, finding := range corerules.CheckMarkupInFileSystem(project, coreautofocustemplate.MarkupDocument(project, page, source, nil)) {
		if finding.RuleID() != ruleID {
			continue
		}
		seen++
		if message := finding.String("message"); !strings.Contains(message, want) {
			t.Errorf("%s: message %q lacks %q", source, message, want)
		}
	}
	if seen != 1 {
		t.Errorf("%s: %d findings of %s", source, seen, ruleID)
	}
}

// HTML applies placeholder to textarea and to text-like inputs only; elsewhere it is neither shown nor exposed.
func TestPlaceholderIsNamedOnlyWhereItApplies(t *testing.T) {
	const rule = "a11y-missing-form-label"
	for _, source := range []string{
		`<input type="date" placeholder="From">`,
		`<input type="datetime-local" placeholder="From">`,
		`<input type="Checkbox" placeholder="From">`,
		`<input type="file" placeholder="From">`,
		`<select placeholder="From"></select>`,
	} {
		checkMessage(t, source, rule, "has no label")
	}
	for _, source := range []string{
		`<input placeholder="From">`,
		`<input type="number" placeholder="From">`,
		`<input type="unknown" placeholder="From">`,
		`<textarea placeholder="From"></textarea>`,
	} {
		checkMessage(t, source, rule, "relies on its placeholder")
	}
}
