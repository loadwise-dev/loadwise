import assert from 'node:assert/strict';
import test from 'node:test';
import { knownRules } from '../../lib/accessibility/rule-ids.js';
import { wcagCriteriaByRule } from '../../lib/accessibility/wcag-criteria.js';
import { explainRule } from '../../lib/shared/explain.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';

test('every accessibility rule declares its WCAG 2.2 criteria', () => {
  assert.deepEqual(Object.keys(wcagCriteriaByRule).sort(), [...knownRules].sort());
  for (const criteria of Object.values(wcagCriteriaByRule)) {
    for (const criterion of criteria) assert.match(criterion, /^\d\.\d\.\d+$/);
  }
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
