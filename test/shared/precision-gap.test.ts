import assert from 'node:assert/strict';
import test from 'node:test';
import { precisionGaps } from '../../scripts/precision-gap.js';

const clusters = (repos: number, tp: number, fp: number) =>
  Object.fromEntries(Array.from({ length: repos }, (_, index) => [`r${index}`, { tp, fp, missed: 0 }]));

test('precisionGaps flags a rule whose dev interval sits above its holdout interval', () => {
  const dev = {
    rules: {},
    ruleClusters: {
      'perf/overfit': clusters(5, 4, 0),
      'perf/steady': clusters(4, 2, 1),
      'perf/thin': clusters(1, 2, 0),
    },
  };
  const holdout = {
    rules: {},
    ruleClusters: {
      'perf/overfit': clusters(5, 0, 4),
      'perf/steady': clusters(4, 2, 1),
      'perf/thin': clusters(1, 0, 2),
    },
  };
  const gaps = precisionGaps(dev, holdout);
  assert.deepEqual(
    gaps.map(({ rule, gap, verdict }) => [rule, gap, verdict]),
    [
      ['perf/overfit', 1, 'overfit'],
      ['perf/thin', 1, 'insufficient-evidence'],
      ['perf/steady', 0, 'consistent'],
    ],
  );
});

test('precisionGaps lists one-sided rules last without a gap', () => {
  const gaps = precisionGaps(
    { rules: { 'sec/dev-only': { tp: 9, fp: 1 }, 'sec/both': { tp: 5, fp: 5 } } },
    { rules: { 'sec/both': { tp: 5, fp: 5 }, 'sec/unlabelled': { tp: 0, fp: 0 } } },
  );
  assert.deepEqual(
    gaps.map(({ rule, gap, verdict }) => [rule, gap, verdict]),
    [
      ['sec/both', 0, 'consistent'],
      ['sec/dev-only', null, 'insufficient-evidence'],
    ],
  );
});
