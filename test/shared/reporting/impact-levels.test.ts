import assert from 'node:assert/strict';
import test from 'node:test';
import { impactLevels, parseMinImpact } from '../../../lib/shared/reporting/impact-levels.js';

test('levels run from low to critical', () => {
  assert.deepEqual(impactLevels, ['low', 'medium', 'high', 'critical']);
});

test('parseMinImpact accepts a level, passes undefined through and rejects anything else', () => {
  assert.equal(parseMinImpact('high'), 'high');
  assert.equal(parseMinImpact(undefined), undefined);
  assert.throws(() => parseMinImpact('severe'), /--min-impact must be one of low, medium, high, critical/);
});
