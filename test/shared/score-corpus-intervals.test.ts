import assert from 'node:assert/strict';
import test from 'node:test';
import {
  clusteredInterval,
  formatInterval,
  intervalsFor,
  pillarClusters,
  ruleClusters,
  wilsonInterval,
} from '../../scripts/score-corpus-intervals.js';
import type { LabelResult } from '../../scripts/score-corpus-metrics.js';

const close = (actual: number, expected: number) =>
  assert.ok(Math.abs(actual - expected) < 1e-3, `${actual} vs ${expected}`);

test('wilsonInterval matches the textbook values', () => {
  const eightOfTen = wilsonInterval(8, 10);
  close(eightOfTen.lower, 0.4902);
  close(eightOfTen.upper, 0.9433);
  const noneOfSixteen = wilsonInterval(0, 16);
  assert.equal(noneOfSixteen.lower, 0);
  close(noneOfSixteen.upper, 0.1936);
});

test('wilsonInterval without trials spans everything', () => {
  assert.deepEqual(wilsonInterval(0, 0), { lower: 0, upper: 1 });
});

test('clusteredInterval keeps the plain Wilson width when repos agree', () => {
  const interval = clusteredInterval([
    { successes: 5, trials: 10 },
    { successes: 5, trials: 10 },
  ]);
  assert.ok(interval);
  assert.equal(interval.effectiveN, 20);
  assert.equal(interval.clusters, 2);
  const plain = wilsonInterval(10, 20);
  close(interval.lower, plain.lower);
});

test('clusteredInterval shrinks the effective sample when repos disagree', () => {
  const interval = clusteredInterval([
    { successes: 10, trials: 10 },
    { successes: 0, trials: 10 },
  ]);
  assert.ok(interval);
  assert.equal(interval.estimate, 0.5);
  assert.equal(interval.n, 20);
  assert.equal(interval.effectiveN, 1);
  assert.ok(interval.upper - interval.lower > 0.7);
});

test('clusteredInterval with one repo falls back to plain Wilson', () => {
  const interval = clusteredInterval([{ successes: 3, trials: 4 }]);
  assert.ok(interval);
  assert.equal(interval.clusters, 1);
  assert.equal(interval.effectiveN, 4);
});

test('unanimous repos cap the effective n at repos x the smallest repo', () => {
  const dominant = clusteredInterval([
    { successes: 50, trials: 50 },
    { successes: 1, trials: 1 },
  ]);
  assert.equal(dominant?.effectiveN, 2);
  assert.ok((dominant?.lower ?? 1) < 0.6);
  const balanced = clusteredInterval(Array.from({ length: 4 }, () => ({ successes: 0, trials: 4 })));
  assert.equal(balanced?.effectiveN, 16);
  close(balanced?.upper ?? 0, 0.1936);
});

test('clusteredInterval is null without labelled sites and ignores empty repos', () => {
  assert.equal(clusteredInterval([]), null);
  assert.equal(clusteredInterval([{ successes: 0, trials: 0 }]), null);
  assert.equal(
    clusteredInterval([
      { successes: 2, trials: 2 },
      { successes: 0, trials: 0 },
    ])?.clusters,
    1,
  );
});

const result = (repo: string, ruleId: string, verdict: string, present: boolean): LabelResult => ({
  key: `${repo} ${ruleId}`,
  repo,
  present,
  label: { pillar: 'perf', ruleId, file: 'a.ts', line: 1, verdict, note: '' },
});

test('ruleClusters counts outcomes per repo like scoreUnits', () => {
  const clusters = ruleClusters([
    result('a', 'r', 'tp', true),
    result('a', 'r', 'missed', true),
    result('a', 'r', 'tp', false),
    result('a', 'r', 'fp', true),
    result('a', 'r', 'fp', false),
    result('b', 'r', 'fp', true),
    { ...result('a', 'r', 'tp', false), ambiguous: true },
    { ...result('c', 'r', 'fp', false), ambiguous: true },
  ]);
  assert.deepEqual(clusters, {
    'perf/r': { a: { tp: 2, fp: 1, missed: 1 }, b: { tp: 0, fp: 1, missed: 0 } },
  });
});

test('pillarClusters sums rules per repo within a pillar', () => {
  const totals = pillarClusters(
    {
      'perf/x': { a: { tp: 1, fp: 0, missed: 0 } },
      'perf/y': { a: { tp: 0, fp: 2, missed: 1 }, b: { tp: 3, fp: 0, missed: 0 } },
      'sec/z': { a: { tp: 5, fp: 0, missed: 0 } },
      'other/w': { a: { tp: 5, fp: 0, missed: 0 } },
    },
    ['perf', 'sec', 'a11y'],
  );
  assert.deepEqual(totals, {
    perf: { a: { tp: 1, fp: 2, missed: 1 }, b: { tp: 3, fp: 0, missed: 0 } },
    sec: { a: { tp: 5, fp: 0, missed: 0 } },
    a11y: {},
  });
});

test('intervalsFor reports precision and recall, null without a denominator', () => {
  const intervals = intervalsFor({ 'perf/x': { a: { tp: 0, fp: 3, missed: 0 } } });
  assert.equal(intervals['perf/x'].precision?.estimate, 0);
  assert.equal(intervals['perf/x'].recall, null);
  assert.equal(formatInterval(null), '-');
  assert.match(formatInterval(intervals['perf/x'].precision), /^0% \[0%, \d+%\] n=3 repos=1/);
});
