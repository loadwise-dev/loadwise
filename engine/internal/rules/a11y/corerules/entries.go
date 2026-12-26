package corerules

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/a11y"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The rule ids checkMarkup can report: those of the element and table-header rules, and of the native-interactive,
// media, interaction-semantics, document-reference and heading-order rules of the autofocus unit.
var markupRuleIDs = []string{
	"a11y-aria-hidden-focus",
	"a11y-aria-role-missing-checked",
	"a11y-button-missing-name",
	"a11y-button-missing-type",
	"a11y-clickable-non-interactive",
	"a11y-data-table-missing-headers",
	"a11y-heading-level-skipped",
	"a11y-html-invalid-lang",
	"a11y-html-missing-lang",
	"a11y-iframe-missing-title",
	"a11y-img-missing-alt",
	"a11y-input-missing-autocomplete",
	"a11y-invalid-aria",
	"a11y-invalid-id-reference",
	"a11y-link-text-not-descriptive",
	"a11y-media-autoplay",
	"a11y-missing-form-label",
	"a11y-nested-interactive",
	"a11y-placeholder-link-action",
	"a11y-positive-tabindex",
	"a11y-svg-image-missing-name",
	"a11y-video-captions-review",
	"a11y-viewport-zoom-disabled",
}

func init() {
	rule.Register(
		// Run the markup rules over every document of the file.
		rule.Entry{
			Hook:  a11y.HookMarkup,
			Name:  "rules#checkMarkup",
			Unit:  unitID,
			Rules: markupRuleIDs,
			File: func(context *rule.Context) {
				for _, document := range a11y.Documents(context) {
					for _, finding := range CheckMarkupInFileSystem(context.FS(), document.(*template.MarkupDocument)) {
						context.Emit(finding)
					}
				}
			},
		},
		// Report the frames whose title may be missing because of a JSX spread.
		rule.Entry{
			Hook:  a11y.HookFrameSpread,
			Name:  "frame-spread-analysis#frameSpreadFindings",
			Unit:  unitID,
			Rules: []string{"a11y-iframe-missing-title"},
			Guard: a11y.HasJsx,
			File: func(context *rule.Context) {
				for _, finding := range FrameSpreadFindingsWithChecker(context.FS(), context.Program.TS, context.Checker, context.File) {
					context.Emit(finding)
				}
			},
		},
	)
}
