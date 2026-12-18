import assert from 'node:assert/strict';
import test from 'node:test';
import { selectKeepSet } from '../../scripts/corpus-coverage.js';

const repo = (name: string, items: string[], costMs = 1000) => ({ name, items: new Set(items), costMs });

test('selectKeepSet covers every item twice when possible and drops redundant repos', () => {
  const repos = [repo('a', ['x', 'y', 'only-a']), repo('b', ['x', 'y']), repo('c', ['x', 'y']), repo('d', ['x'])];
  const { keep, drop, shortfalls } = selectKeepSet(repos);
  assert.deepEqual(keep, ['a', 'b']);
  assert.deepEqual(drop, ['c', 'd']);
  assert.deepEqual(shortfalls, {});
});

test('selectKeepSet prefers cheaper repos for equal coverage', () => {
  const repos = [repo('slow', ['x'], 9000), repo('fast', ['x'], 1000), repo('mid', ['x'], 2000)];
  assert.deepEqual(selectKeepSet(repos).keep, ['fast', 'mid']);
});
