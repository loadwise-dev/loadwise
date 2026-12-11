import type { ImpactLevel } from '../shared/types.js';

// Rules about markup that people using screen readers, keyboards or zoom cannot use. JSX is read from the shared
// TypeScript pass; HTML files and Vue, Svelte and Angular templates are read as markup files beside it.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const knownRules: ReadonlySet<string> = new Set([
  'a11y-aria-hidden-focus',
  'a11y-aria-role-missing-checked',
  'a11y-button-missing-name',
  'a11y-button-missing-type',
  'a11y-clickable-non-interactive',
  'a11y-competing-autofocus',
  'a11y-data-table-missing-headers',
  'a11y-heading-level-skipped',
  'a11y-html-invalid-lang',
  'a11y-html-missing-lang',
  'a11y-iframe-missing-title',
  'a11y-img-missing-alt',
  'a11y-input-missing-autocomplete',
  'a11y-invalid-aria',
  'a11y-invalid-id-reference',
  'a11y-link-text-not-descriptive',
  'a11y-media-autoplay',
  'a11y-missing-form-label',
  'a11y-nested-interactive',
  'a11y-placeholder-link-action',
  'a11y-positive-tabindex',
  'a11y-svg-image-missing-name',
  'a11y-video-captions-review',
  'a11y-viewport-zoom-disabled',
]);

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const impactByRule: Readonly<Record<string, ImpactLevel>> = {
  'a11y-aria-hidden-focus': 'high',
  'a11y-aria-role-missing-checked': 'high',
  'a11y-button-missing-name': 'high',
  'a11y-button-missing-type': 'medium',
  'a11y-clickable-non-interactive': 'high',
  'a11y-competing-autofocus': 'low',
  'a11y-data-table-missing-headers': 'medium',
  'a11y-heading-level-skipped': 'low',
  'a11y-html-invalid-lang': 'medium',
  'a11y-html-missing-lang': 'medium',
  'a11y-iframe-missing-title': 'medium',
  'a11y-img-missing-alt': 'high',
  'a11y-input-missing-autocomplete': 'low',
  'a11y-invalid-aria': 'high',
  'a11y-invalid-id-reference': 'high',
  'a11y-link-text-not-descriptive': 'medium',
  'a11y-media-autoplay': 'medium',
  'a11y-missing-form-label': 'high',
  'a11y-nested-interactive': 'high',
  'a11y-placeholder-link-action': 'medium',
  'a11y-positive-tabindex': 'medium',
  'a11y-svg-image-missing-name': 'high',
  'a11y-video-captions-review': 'low',
  'a11y-viewport-zoom-disabled': 'high',
};

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const descriptionByRule: Readonly<Record<string, string>> = {
  'a11y-aria-hidden-focus': 'A control in the Tab order is hidden from assistive technology by aria-hidden.',
  'a11y-aria-role-missing-checked': 'A custom checkbox, switch, or radio does not expose its checked state.',
  'a11y-button-missing-name': 'A native button has no accessible name.',
  'a11y-button-missing-type':
    'A button associated with a form has a click handler but no explicit type, so clicking it can also submit the form.',
  'a11y-clickable-non-interactive':
    'A click handler sits on a non-interactive element without a role and keyboard support, so keyboard users cannot activate it.',
  'a11y-competing-autofocus': 'More than one visible control requests autofocus in the same static document scope.',
  'a11y-data-table-missing-headers': 'A named rectangular data table has no header cells.',
  'a11y-heading-level-skipped': 'A heading jumps more than one level down, which leaves a gap in the page outline.',
  'a11y-html-invalid-lang': 'The html element has a malformed static language tag.',
  'a11y-html-missing-lang': 'The html element has no lang attribute, so screen readers guess the pronunciation.',
  'a11y-iframe-missing-title': 'An iframe has no title, so screen readers cannot say what it contains.',
  'a11y-img-missing-alt': 'An image has no alt text, so screen readers announce its file name or nothing.',
  'a11y-input-missing-autocomplete':
    'An input for personal data has no autocomplete, so browsers cannot fill it in for people who find typing hard.',
  'a11y-invalid-aria': 'An ARIA attribute or role is misspelled or invalid, so assistive technology ignores it.',
  'a11y-invalid-id-reference': 'A complete static HTML document contains an ambiguous or missing ID reference.',
  'a11y-link-text-not-descriptive': 'A link says only "click here" or "read more", so it means nothing out of context.',
  'a11y-media-autoplay': 'A video or audio element plays on its own with sound, so it talks over screen readers.',
  'a11y-missing-form-label': 'A form control has no label, so screen readers announce it without its purpose.',
  'a11y-nested-interactive': 'A native button and link are nested, making their focus and activation ambiguous.',
  'a11y-placeholder-link-action': 'An anchor with an activation handler has no usable navigation destination.',
  'a11y-positive-tabindex': 'A positive tabindex reorders keyboard focus away from the visual order.',
  'a11y-svg-image-missing-name': 'A visible SVG exposed as an image has no accessible name.',
  'a11y-video-captions-review': 'A native video with controls has no visible evidence of captions.',
  'a11y-viewport-zoom-disabled':
    'The viewport meta tag disables zoom, so people with low vision cannot enlarge the page.',
};

export { knownRules, impactByRule, descriptionByRule };
