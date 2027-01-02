import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  classifyTrend,
  findComparableBenchmark,
  readPriorSnapshot,
  sameBenchmarkConditions,
  summarizeTimings,
} from '../../scripts/benchmark-trends.js';
import { tempDirectory } from './temp-project.js';

test('three benchmark timings retain a median and their observed range', () => {
  assert.deepEqual(summarizeTimings([25, 20, 22]), { median: 22, minimum: 20, maximum: 25 });
});

test('timing trends distinguish a noisy overlap from changes outside observed ranges', () => {
  const baseline = { median: 22, minimum: 20, maximum: 25 };
  assert.equal(classifyTrend({ median: 25, minimum: 23, maximum: 28 }, baseline), 'within observed noise');
  assert.equal(classifyTrend({ median: 29, minimum: 27, maximum: 31 }, baseline), 'slower');
  assert.equal(classifyTrend({ median: 16, minimum: 13, maximum: 18 }, baseline), 'faster');
  assert.equal(classifyTrend(baseline), 'baseline');
});

test('benchmark comparisons require matching sample counts and environments regardless of JSON field order', () => {
  const current = {
    environment: { node: 'node', platform: 'os', arch: 'arch', cpu: 'cpu', image: 'image' },
    sampleCount: 3,
  };
  const reordered = { image: 'image', node: 'node', platform: 'os', arch: 'arch', cpu: 'cpu' };
  assert.equal(sameBenchmarkConditions(current, { ...current, environment: reordered }), true);
  assert.equal(sameBenchmarkConditions(current, { ...current, sampleCount: 1 }), false);
  assert.equal(sameBenchmarkConditions(current, { ...current, environment: { ...reordered, cpu: 'other' } }), false);
});

test('benchmarks in the same environment start a new baseline when the workload changes', () => {
  const previous = { benchmark: 'scanner', workloadId: 'original', samples: [], median: 22, minimum: 20, maximum: 25 };
  const changed = { ...previous, workloadId: 'changed', median: 32, minimum: 30, maximum: 35 };
  assert.equal(findComparableBenchmark(previous, [previous]), previous);
  assert.equal(classifyTrend(changed, findComparableBenchmark(changed, [previous])), 'baseline');
});

test('an optional prior benchmark artifact with invalid data starts a new baseline', (context) => {
  const directory = tempDirectory(context, 'loadwise-benchmark-trends-');
  const filename = path.join(directory, 'previous.json');
  const warn = context.mock.method(console, 'warn', () => {});
  assert.equal(readPriorSnapshot(), undefined);
  assert.equal(readPriorSnapshot(filename), undefined);
  assert.equal(warn.mock.callCount(), 0);

  fs.writeFileSync(filename, '{ "revision":');
  assert.equal(readPriorSnapshot(filename), undefined);
  assert.match(String(warn.mock.calls[0].arguments[0]), /invalid JSON.*new baseline/);

  const record = {
    benchmark: 'scanner',
    workloadId: 'fixture',
    median: 22,
    minimum: 22,
    maximum: 22,
    samples: [{ milliseconds: 22, workloadOutput: 'fixture' }],
  };
  const snapshot = {
    revision: 'a'.repeat(40),
    environment: { node: 'node', platform: 'os', arch: 'arch', cpu: 'cpu', image: 'image' },
    sampleCount: 1,
    benchmarks: [record],
  };
  fs.writeFileSync(filename, JSON.stringify({ ...snapshot, benchmarks: [{ ...record, median: '22' }] }));
  assert.equal(readPriorSnapshot(filename), undefined);
  assert.match(String(warn.mock.calls[1].arguments[0]), /required fields.*new baseline/);

  const inconsistent = { ...record, minimum: 1, median: 2, maximum: 3 };
  fs.writeFileSync(filename, JSON.stringify({ ...snapshot, benchmarks: [inconsistent] }));
  assert.equal(readPriorSnapshot(filename), undefined);
  assert.match(String(warn.mock.calls[2].arguments[0]), /required fields.*new baseline/);

  fs.writeFileSync(filename, JSON.stringify({ ...snapshot, benchmarks: [record, record] }));
  assert.equal(readPriorSnapshot(filename), undefined);
  assert.match(String(warn.mock.calls[3].arguments[0]), /required fields.*new baseline/);

  fs.writeFileSync(filename, JSON.stringify(snapshot));
  assert.deepEqual(readPriorSnapshot(filename), snapshot);
  assert.equal(warn.mock.callCount(), 4);
});
