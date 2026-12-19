// Port of lib/accessibility/rule-ids.ts.
// Rules about markup that people using screen readers, keyboards or zoom cannot use. JSX is read from the shared
// TypeScript pass; HTML files and Vue, Svelte and Angular templates are read as markup files beside it.
package template

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// KnownRules is knownRules. Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var KnownRules = jskit.NewSet(
	"a11y-aria-hidden-focus",
	"a11y-aria-role-missing-checked",
	"a11y-button-missing-name",
	"a11y-button-missing-type",
	"a11y-clickable-non-interactive",
	"a11y-competing-autofocus",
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
)

// ImpactByRule is impactByRule. Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var ImpactByRule = func() *jskit.Map[string, model.ImpactLevel] {
	impacts := jskit.NewMap[string, model.ImpactLevel]()
	impacts.Set("a11y-aria-hidden-focus", model.ImpactLevel("high"))
	impacts.Set("a11y-aria-role-missing-checked", model.ImpactLevel("high"))
	impacts.Set("a11y-button-missing-name", model.ImpactLevel("high"))
	impacts.Set("a11y-button-missing-type", model.ImpactLevel("medium"))
	impacts.Set("a11y-clickable-non-interactive", model.ImpactLevel("high"))
	impacts.Set("a11y-competing-autofocus", model.ImpactLevel("low"))
	impacts.Set("a11y-data-table-missing-headers", model.ImpactLevel("medium"))
	impacts.Set("a11y-heading-level-skipped", model.ImpactLevel("low"))
	impacts.Set("a11y-html-invalid-lang", model.ImpactLevel("medium"))
	impacts.Set("a11y-html-missing-lang", model.ImpactLevel("medium"))
	impacts.Set("a11y-iframe-missing-title", model.ImpactLevel("medium"))
	impacts.Set("a11y-img-missing-alt", model.ImpactLevel("high"))
	impacts.Set("a11y-input-missing-autocomplete", model.ImpactLevel("low"))
	impacts.Set("a11y-invalid-aria", model.ImpactLevel("high"))
	impacts.Set("a11y-invalid-id-reference", model.ImpactLevel("high"))
	impacts.Set("a11y-link-text-not-descriptive", model.ImpactLevel("medium"))
	impacts.Set("a11y-media-autoplay", model.ImpactLevel("medium"))
	impacts.Set("a11y-missing-form-label", model.ImpactLevel("high"))
	impacts.Set("a11y-nested-interactive", model.ImpactLevel("high"))
	impacts.Set("a11y-placeholder-link-action", model.ImpactLevel("medium"))
	impacts.Set("a11y-positive-tabindex", model.ImpactLevel("medium"))
	impacts.Set("a11y-svg-image-missing-name", model.ImpactLevel("high"))
	impacts.Set("a11y-video-captions-review", model.ImpactLevel("low"))
	impacts.Set("a11y-viewport-zoom-disabled", model.ImpactLevel("high"))
	return impacts
}()

// DescriptionByRule is descriptionByRule. Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var DescriptionByRule = func() *jskit.Map[string, string] {
	descriptions := jskit.NewMap[string, string]()
	descriptions.Set("a11y-aria-hidden-focus", "A control in the Tab order is hidden from assistive technology by aria-hidden.")
	descriptions.Set("a11y-aria-role-missing-checked", "A custom checkbox, switch, or radio does not expose its checked state.")
	descriptions.Set("a11y-button-missing-name", "A native button has no accessible name.")
	descriptions.Set("a11y-button-missing-type", "A button associated with a form has a click handler but no explicit type, so clicking it can also submit the form.")
	descriptions.Set("a11y-clickable-non-interactive", "A clickable element may lack keyboard focus or activation, even with a button role.")
	descriptions.Set("a11y-competing-autofocus", "More than one visible control requests autofocus in the same static document scope.")
	descriptions.Set("a11y-data-table-missing-headers", "A named rectangular data table has no header cells.")
	descriptions.Set("a11y-heading-level-skipped", "A heading jumps more than one level down, which leaves a gap in the page outline.")
	descriptions.Set("a11y-html-invalid-lang", "The html element has a malformed static language tag.")
	descriptions.Set("a11y-html-missing-lang", "The html element has no lang attribute, so screen readers guess the pronunciation.")
	descriptions.Set("a11y-iframe-missing-title", "An iframe has no title, so screen readers cannot say what it contains.")
	descriptions.Set("a11y-img-missing-alt", "An image has no alt text, so screen readers announce its file name or nothing.")
	descriptions.Set("a11y-input-missing-autocomplete", "An input for personal data has no autocomplete, so browsers cannot fill it in for people who find typing hard.")
	descriptions.Set("a11y-invalid-aria", "An ARIA attribute or role is misspelled or invalid, so assistive technology ignores it.")
	descriptions.Set("a11y-invalid-id-reference", "A complete static HTML document contains an ambiguous or missing ID reference.")
	descriptions.Set("a11y-link-text-not-descriptive", "A link says only \"click here\" or \"read more\", so it means nothing out of context.")
	descriptions.Set("a11y-media-autoplay", "A video or audio element plays on its own with sound, so it talks over screen readers.")
	descriptions.Set("a11y-missing-form-label", "A form control has no label, so screen readers announce it without its purpose.")
	descriptions.Set("a11y-nested-interactive", "Nested buttons or links make focus and activation ambiguous.")
	descriptions.Set("a11y-placeholder-link-action", "An anchor with an activation handler has no usable navigation destination.")
	descriptions.Set("a11y-positive-tabindex", "A positive tabindex reorders keyboard focus away from the visual order.")
	descriptions.Set("a11y-svg-image-missing-name", "A visible SVG exposed as an image has no accessible name.")
	descriptions.Set("a11y-video-captions-review", "A native video with controls has no visible evidence of captions.")
	descriptions.Set("a11y-viewport-zoom-disabled", "The viewport meta tag disables zoom, so people with low vision cannot enlarge the page.")
	return descriptions
}()
