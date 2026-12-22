import assert from 'node:assert/strict';
import test from 'node:test';
import { knownRules } from '../../lib/shared/rules/accessibility/rule-ids.js';
import { wcagCriteriaByRule } from '../../lib/shared/rules/accessibility/wcag-criteria.js';
import { explainRule } from '../../lib/shared/explain.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';

test('every accessibility rule declares its WCAG 2.2 criteria', () => {
  assert.deepEqual(Object.keys(wcagCriteriaByRule).sort(), [...knownRules].sort());
  // Group the reviewed associations by success criterion so that adding a tag requires an explicit review.
  // https://www.w3.org/TR/WCAG22/
  const rulesByCriterion: Record<string, string[]> = Object.create(null);
  for (const [rule, criteria] of Object.entries(wcagCriteriaByRule)) {
    for (const criterion of criteria) (rulesByCriterion[criterion] ??= []).push(rule);
  }
  assert.deepEqual(
    { ...rulesByCriterion },
    {
      '1.1.1': ['a11y-img-missing-alt', 'a11y-svg-image-missing-name'],
      '1.2.2': ['a11y-video-captions-review'],
      '1.3.1': ['a11y-data-table-missing-headers', 'a11y-missing-form-label'],
      '1.3.5': ['a11y-input-missing-autocomplete'],
      '1.4.2': ['a11y-media-autoplay'],
      '1.4.4': ['a11y-viewport-zoom-disabled'],
      '2.1.1': ['a11y-clickable-non-interactive'],
      '2.4.3': ['a11y-positive-tabindex'],
      '2.4.4': ['a11y-link-text-not-descriptive'],
      '3.1.1': ['a11y-html-invalid-lang', 'a11y-html-missing-lang'],
      '3.3.2': ['a11y-missing-form-label'],
      '4.1.2': [
        'a11y-aria-hidden-focus',
        'a11y-aria-role-missing-checked',
        'a11y-button-missing-name',
        'a11y-iframe-missing-title',
        'a11y-invalid-aria',
        'a11y-missing-form-label',
        'a11y-nested-interactive',
      ],
    },
  );
});

test('explain prints the criteria of a rule that has them and nothing for one that has none', () => {
  assert.match(explainRule('a11y-img-missing-alt'), /^WCAG 2\.2: 1\.1\.1$/m);
  assert.doesNotMatch(explainRule('a11y-button-missing-type'), /WCAG/);
});

test('SARIF tags accessibility rules with their WCAG criteria and leaves rules without any untagged', () => {
  const findings = ['a11y-missing-form-label', 'a11y-button-missing-type'].map((ruleId) => ({
    file: 'App.tsx',
    ruleId,
    message: 'Finding.',
    line: 1,
  }));
  const log = JSON.parse(formatSarif([{ pillar: 'accessibility', root: process.cwd(), report: { findings } }]));
  const [labelRule, typeRule] = log.runs[0].tool.driver.rules;
  assert.deepEqual(labelRule.properties.tags, ['wcag-1.3.1', 'wcag-3.3.2', 'wcag-4.1.2']);
  assert.equal(typeRule.properties.tags, undefined);
});
