// The WCAG 2.2 success criteria each accessibility rule relates to. An empty list marks a rule that is best practice or
// whose criterion depends on context. Keep sorted by rule id; test/accessibility/wcag-criteria.test.ts checks coverage.
const wcagCriteriaByRule: Readonly<Record<string, readonly string[]>> = {
  'a11y-aria-hidden-focus': ['4.1.2'],
  'a11y-aria-role-missing-checked': ['4.1.2'],
  'a11y-button-missing-name': ['4.1.2'],
  'a11y-button-missing-type': [],
  'a11y-clickable-non-interactive': ['2.1.1'],
  'a11y-competing-autofocus': [],
  'a11y-data-table-missing-headers': ['1.3.1'],
  'a11y-heading-level-skipped': [],
  'a11y-html-invalid-lang': ['3.1.1'],
  'a11y-html-missing-lang': ['3.1.1'],
  'a11y-iframe-missing-title': ['4.1.2'],
  'a11y-img-missing-alt': ['1.1.1'],
  'a11y-input-missing-autocomplete': ['1.3.5'],
  'a11y-invalid-aria': ['4.1.2'],
  'a11y-invalid-id-reference': [],
  'a11y-link-text-not-descriptive': ['2.4.4'],
  'a11y-media-autoplay': ['1.4.2'],
  'a11y-missing-form-label': ['1.3.1', '3.3.2', '4.1.2'],
  'a11y-nested-interactive': ['4.1.2'],
  'a11y-placeholder-link-action': [],
  'a11y-positive-tabindex': ['2.4.3'],
  'a11y-svg-image-missing-name': ['1.1.1'],
  'a11y-video-captions-review': ['1.2.2'],
  'a11y-viewport-zoom-disabled': ['1.4.4'],
};

/** The criteria of an accessibility rule; empty for other checkers' rules and for best-practice rules. */
function wcagCriteriaOf(ruleId: string): readonly string[] {
  return Object.hasOwn(wcagCriteriaByRule, ruleId) ? wcagCriteriaByRule[ruleId] : [];
}

export { wcagCriteriaByRule, wcagCriteriaOf };
