import assert from 'node:assert/strict';
import test from 'node:test';
import { validateParallelReads } from '../../../lib/shared/parallel-reads-policy.js';

const groups = [
  { from: '@app/reads', exports: ['fetchUser', 'fetchPosts', 'cached', 'sameUser'] },
  { from: '@app/reads', exports: ['fetchVotes', 'fetchPosts'] },
];

test('parallelReads rejects ambiguous groups and validates without selecting a compiler', () => {
  for (const invalid of [
    null,
    {},
    [],
    [{}],
    [{ from: '../reads', exports: ['a', 'b'] }],
    [{ from: '@app/reads', exports: ['a'] }],
    [{ from: '@app/reads', exports: ['a', 'a'] }],
    [{ from: '@app/reads', exports: ['a', 'bad*'] }],
    [{ ...groups[0], unexpected: true }],
  ]) {
    assert.throws(() => validateParallelReads(invalid), /parallelReads/);
  }
});
