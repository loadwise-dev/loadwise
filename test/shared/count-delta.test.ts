import assert from 'node:assert/strict';
import test from 'node:test';
import { countBy, newEntries } from '../../scripts/count-delta.js';

test('count increases appear once each in first-seen order after the change', () => {
  const before = countBy(['same', 'fewer', 'fewer', 'more', 'removed'], (key) => key);
  const after = countBy(['new', 'fewer', 'more', 'same', 'more', 'new', 'more', 'another'], (key) => key);
  assert.deepEqual(newEntries(after, before), ['new', 'more', 'another']);
  assert.deepEqual(newEntries(before, after), ['fewer', 'removed']);
  assert.deepEqual(newEntries(after, after), []);
});
