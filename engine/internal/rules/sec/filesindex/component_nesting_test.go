package filesindex

import (
	"strings"
	"testing"
)

// A case of test/security/template-html.test.ts.
func TestExcessiveElementNestingLeavesComponentCoverageIncomplete(t *testing.T) {
	const depthBeyondLimit = 501
	nested := func(markup string) string {
		return strings.Repeat("<div>\n", depthBeyondLimit) + markup + strings.Repeat("</div>\n", depthBeyondLimit)
	}
	for file, markup := range map[string]string{
		"Preview.vue":    "<template>" + nested(`<span v-html="notice"></span>`) + "</template>",
		"Preview.svelte": nested("<span>{@html notice}</span>"),
	} {
		result := CheckComponentMarkup(file, markup)
		if !strings.Contains(result.SkipReason, "element nesting limit") || len(result.Findings) != 0 {
			t.Errorf("%s: %q, %d findings", file, result.SkipReason, len(result.Findings))
		}
	}
}
