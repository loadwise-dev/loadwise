import assert from 'node:assert/strict';
import test from 'node:test';
import { formatImpact } from '../../../lib/shared/reporting/impact-text.js';

test('every printed number carries a label and unmeasured milliseconds are withheld', () => {
  assert.equal(
    formatImpact({ kind: 'estimated', before: 900, after: 30, unit: 'ms', method: 'guess' }),
    undefined,
    'I7: no millisecond value without a measurement',
  );
  assert.equal(
    formatImpact({
      kind: 'estimated',
      measured: ['before'],
      before: 412,
      after: 11,
      unit: 'ms',
      method: 'OTLP span durations',
    }),
    'Impact: 412 ms measured -> ~11 ms estimated; method: OTLP span durations.',
  );
  assert.equal(
    formatImpact({ kind: 'estimated', before: 1520.4, after: 8, unit: 'planner cost', method: 'HypoPG' }),
    'Impact: ~1,520 planner cost estimated -> ~8 planner cost estimated; method: HypoPG.',
  );
  assert.equal(
    formatImpact({ kind: 'measured', before: 2400, after: 3.25, unit: 'ms', method: 'median of 5 runs.' }),
    'Impact: 2.4 s measured -> 3.3 ms measured; method: median of 5 runs.',
  );
  assert.equal(formatImpact(undefined), undefined);
});
