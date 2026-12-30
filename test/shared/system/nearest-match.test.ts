import assert from 'node:assert/strict';
import test from 'node:test';
import { nearestMatch } from '../../../lib/shared/system/nearest-match.js';

test('nearestMatch accepts a swap after insertions or deletions at the edit limit', () => {
  const input = 'abcdefghij';
  const inserted = 'xxabcdefghji';
  const deleted = 'cdefghji';
  assert.equal(nearestMatch(input, [inserted]), inserted);
  assert.equal(nearestMatch(input, [deleted]), deleted);
  assert.equal(nearestMatch(input, [deleted, inserted]), deleted);
  assert.equal(nearestMatch(input, [inserted, 'abcdefghji']), 'abcdefghji');
  assert.equal(nearestMatch(input, ['xxxabcdefghji', 'defghji']), undefined);
});
