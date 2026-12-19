package corerules

import (
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/a11y"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

// The rule ids checkMarkup can report: the elements rules of rules.ts and table-headers.ts, and the ones of the
// autofocus unit's modules that rules.ts calls (native-interactive, media-rules, interaction-semantics,
// document-reference-rules, heading-order).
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
		// `documents.flatMap((document) => checkMarkup(document))` of analyze.ts.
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
		// `findings.push(...frameSpreadFindings(program, sourceFile))` of analyze.ts.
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
