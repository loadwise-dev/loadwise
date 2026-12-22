import assert from 'node:assert/strict';
import test from 'node:test';
import { examples, exampleFor } from '../../lib/maintainability/examples.js';
import { knownRules } from '../../lib/shared/rules/maintainability/rule-ids.js';

test('every reported ruleId has a compact before/after example', () => {
  const ruleIds = knownRules;
  assert.ok(ruleIds.size >= 7, 'the scan should find every rule');
  for (const ruleId of ruleIds) {
    const example = exampleFor(ruleId);
    assert.ok(example, ruleId + ' has no example');
    for (const side of [example.before, example.after]) {
      assert.ok(side.length >= 2 && side.length <= 6, ruleId + ' example must be 2-6 lines');
    }
  }
});

test('examples do not describe rules that are never reported', () => {
  const ruleIds = knownRules;
  for (const ruleId of Object.keys(examples)) assert.ok(ruleIds.has(ruleId), ruleId + ' is not reported');
});
